package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	terraform "github.com/dimipaun/fugaro/deploy/terraform"
	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/basepin"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	// The managed-mode package of internal/managed, aliased because this file
	// already imports internal/infra/managed as managed (the creation fact's
	// object): managedmode is the package of the managed apply path, and the
	// state bucket below is its first caller in the CLI (Task 3.1's apply is
	// the next).
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/mirror"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/preflight"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/safetext"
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
	publishedPolicy                 *projectpolicy.Policy
	cloud                           cloudOptions
	schedulerRegion                 string
	runsBucket, stateBucket         string
	baseImages                      []string
	baseKinds                       []string // --base: base kinds to mirror now
	imageSource                     string   // --image-source: a fork's own release registry/owner
	expectDigests                   []string // --expect-digest KIND=sha256:...: the digest a release tag must resolve to
	replaceImages                   []string // --replace-image KIND: kinds (history) whose tag in your registry may be replaced, each an ordinary covered step (askCovered: D12's answer of 2026-10-20 covers it in both doors, and a person at a real terminal confirms it there, typing nothing); a base kind is refused there, since nothing is copied for it any more
	operators, admins               []string
	budget                          int64
	budgetCurrency, billingAccount  string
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

func newInitCmdWith(o *initOptions, d convergeDoor) *cobra.Command {
	o.door = d.name
	cmd := &cobra.Command{
		Use:   d.use,
		Short: d.short,
		Long:  d.long,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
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
					err = runInit(r)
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
			return userErr("--%s is gone: fugaro update retires the roots a shared-job profile replaced, at your own terminal's confirmations (fugaro update --help)", retiredRetireFlag)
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
	f.StringVar(&o.rigor, "rigor", "", "answer the wizard's rigor question without a terminal: the project's default rigor mode, written as defaults.rigor.default of the project layer this run writes and publishes. One of poc, startup, pro or critical; pro keeps what a project that says nothing runs today, and it is not taken for you where nobody can be asked — a scripted run without this flag is refused. hotfix is not a mode a layer sets: it is an operator's own per-run mode, `fugaro run --mode hotfix`. It is a first run's flag: on a project that already has a config it is refused by name, and the one command that changes a project's default is fugaro rigor set")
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
	f.StringArrayVar(&o.operators, "operator", nil, "an IAM member who may start and watch runs (the operator role; repeatable; default: the local config's, and for a new config you, the authenticated user)")
	f.StringArrayVar(&o.admins, "admin", nil, "an IAM member who may onboard repositories, apply Terraform and submit builds (the admin role; repeatable; default: the local config's, and for a new config you, the authenticated user)")
	f.Int64Var(&o.budget, "budget", 0, budgetFlagHelp(d))
	f.StringVar(&o.budgetCurrency, "budget-currency", "", "the budget's currency, such as USD")
	f.StringVar(&o.billingAccount, "billing-account", "", "the billing account the budget is on")
	f.StringVar(&o.alertEmail, "alert-email", "", "where failed image checks and rebuilds are reported (default: the local config's)")
	f.BoolVar(&o.noLogIsolation, "no-log-isolation", false, "leave Fugaro job logs in _Default instead of their own log bucket")
	f.StringVar(&o.registryCleanup, "registry-cleanup", "", "Artifact Registry cleanup: dry-run (the default), on or off")
	f.StringVar(&o.firebase, "firebase-project", "", "turn the shared budget on: the value is the installation's own GCP project id (the default; the flag is only needed to turn the shared budget on), and any other id is refused. It is the flag that asks for the backend — a run without it builds none — and that backend is three applies: the database's rules and mark, the Firestore history database (the run creates it in the installation's own region where Firestore offers it, and otherwise in the place's default region, and its location is permanent: where the run creates the database it prints where, and that the location can never be changed, and creates it, asking nothing — nothing is typed, and --json, a pipe and a coding agent's session are no different; it is already there on a run that re-converges an installation that has it) and the config")
	f.StringVar(&o.budgetMode, "budget-mode", "", "with --firebase-project: observe or enforce: the jobs' budget mode in the project config, and the project-wide mode in the database (an absent one is seeded observe)")
	f.StringArrayVar(&o.budgetAdmins, "budget-admin", nil, "with --firebase-project: an IAM member who may change caps and kill switches besides the GCP project's owners and editors (repeatable; default: the local config's terraform.budget_admins)")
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
	// and the retirement of the roots a shared-job profile replaced -- so the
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
	// warnRepeats counts each warning text the run has said, so warn prints a
	// text once and a step's end can show how often it came.
	warnRepeats map[string]int
	// repoNotes are the per-repository notes the update screen has yet to print,
	// grouped by their text with the name taken out (warnRepo).
	repoNotes []repoNote
	// warnMu guards the result's warnings and warnRepeats: the catalog rebuild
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
	fb               *infra.FirebaseOutputs
	mutate           func(*localcfg.Config)
	installLabel     string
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
	accessDerive func(ctx context.Context) (operators, admins []string, ok bool, err error)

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
	pin          *configPin
	agentPub     *localcfg.Config
	agentFile    *localcfg.Config
	agentData    []byte
	agentGen     int64
	agentViewErr error
	agentNoDoc   bool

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
	if !w.keep && r.o.doorName() == updateDoor.name && (!endsLine(p) || strings.Contains(strings.ToUpper(string(p)), "CONFIRM")) {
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

// logOnly reports whether the update screen leaves p to the log (D4448): a
// plain line of the run, which no step surrounds or whose step summary says it.
// What a person must read stays: screenLine names it (warnings, left-for-you,
// stops, in-flight notes), and a prompt (a write that leaves the cursor
// mid-line) never matches.
func (r *initRun) logOnly(p []byte) bool {
	if r.o.doorName() != updateDoor.name || r.o.planOnly || !endsLine(p) {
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

func (w questionWriter) Write(p []byte) (int, error) {
	if !endsLine(p) || strings.Contains(strings.ToUpper(string(p)), "CONFIRM") {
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
// says once that the change applies at its next run (R18).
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
// made now applies at the update's next run. It waits for nothing and any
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
		fmt.Fprintf(r.notes(), "%s is updating project %s; this change applies at its next update\n", h.Who(), lc.GCPProject)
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
	}
	spec, err := installOptions(o, lc)
	if err != nil {
		return err
	}
	if o.printVars {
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
	fmt.Fprintf(r.w, "⚠ CONFIRM: this MARKS project %s as Fugaro-managed (gs://fugaro-runs-%s/%s and the label %s=%s): its applies then need no confirmation at all, and the deterministic gate, the inventory and the owner's delete list stand in for one. It carries %s=%s, %s.\n",
		id, id, managed.MarkerObject, managed.ProjectLabelKey, managed.ProjectLabelValue, infra.CreatedLabelKey, r.resumedCreation, says)
	ok, err := r.confirmNow("mark project " + id + " as Fugaro-managed?")
	if err != nil || !ok {
		r.warn(later)
		return false
	}
	return true
}

// markCreated records the creation fact in the runs bucket of a project
// this run created (or resumed: creation), and sets up the state bucket a managed apply keeps its
// state in: the object at the bucket's root that no credential a run
// holds can write (internal/infra/managed, design D56/D57; Task 0.1 of
// docs/managed-projects/implementation-plan.md) and D77's dedicated
// fugaro-managed-tfstate-<project> (Task 1.5 (3) of the same plan). A later
// run reads the marker to know the project is Fugaro's own, so it is written
// by the run that knows the fact, on the operator's own credentials, and by
// nothing else: the project stage runs first and the runs bucket does not
// exist until the installation stage has applied, so this is the one place
// and the one moment either step can run from.
//
// The fact is the project this run created, and nothing else (D73: adding
// Firebase to an existing project is not creating one, so update --firebase-project
// writes nothing). It has two halves since Task 3.0 — the object above, and
// the fugaro_managed label on the GCP project itself — and they are written
// here together because they are one fact about one creation: the read
// requires both (managed.readFact), so a run that wrote one and not the other
// has marked nothing and says so rather than reporting a half-mark. This is
// the only writer of either, and it is on the operator-run creating path, so
// neither mark has a path from a coding agent's session or from a managed
// apply.
//
// The write itself refuses anything but that fact
// (managed.WriteMarker, managed.WriteManagedLabel); what is here is the rest: which bucket — the
// project's own, under the name the read of Task 0.2 looks in and no other —
// which project number, and what to say when it cannot be written.
//
// It runs at the end of the converge and never changes its outcome: the
// engine calls it from outcome, before the result is printed, so what it
// warns is in the account a --json consumer reads and not only on stderr. A run that
// created the project and then failed later still records the fact — the
// project exists, and the part of the work that succeeded must not be lost
// — and a write that fails is a warning, never a failure of the run: an
// unmarked project is the fail-closed direction (nothing is skipped for it,
// which is where a project that was not created in this run stays).
//
// The budget a managed fact records is never one the run failed to create:
// the Terraform budget is a resource of the installation root, and the fact
// is written only when r.res.Outputs names the runs bucket, which only
// writeConfig sets, after that root's apply succeeded. An apply the budget
// failed (a currency that is not the billing account's, say) leaves Outputs
// unset, so the project is left unmarked and the warning below says so
// (TestManagedFactIsNotWrittenWhenTheInstallationApplyFails). Later stages
// (images, secrets, the repository) do not carry the budget, so their
// failure does not take back a fact the installation apply made true. The
// figures themselves are checked before anything is created
// (checkCreateProject, managed.Budget.Check).
func (e *initEngine) markCreated(ctx context.Context) {
	r := e.r
	if c := r.o.created; c != nil {
		// projectExisted is the last read's answer, and the stage reads the
		// project again after creating it: it was there before this run only
		// if this run did not create it.
		c.Created, c.Existed = r.res.Created, r.projectExisted && r.res.Created == ""
	}
	// created is the project this converge marks, and it is one of three
	// things. Created is set by the project stage alone, inside its create
	// branch, and Adopted beside it, inside its adopt branch (projectStage.Apply
	// in init_project.go): a project that was there and held nothing of
	// Fugaro's, which this run uses as if it had created it (the owner's
	// ruling of 2026-11-22) and marks exactly as a creation is marked — the
	// run decided to adopt it on what it read of the project itself, so there
	// is no label of anyone's to confirm. The other is a resumed project (the
	// owner's ruling of 2026-10-23: a setup resumed by a later run is managed
	// by default): the project stage read a project carrying
	// fugaro_created=true or fugaro_created=adopted, the label the run that
	// made it Fugaro's wrote (infra.CreateProject, infra.WriteAdoptedLabel).
	// That label is forgeable by anyone who may update the project, so it only
	// says which project to ask about: the mark is written only where a person
	// at their own terminal confirms the step (confirmResumedMark; nothing is
	// typed there, the policy's confirmations being gone — T7), and never
	// under --yes, --non-interactive, --json or in a coding agent's session.
	// It is asked only once the installation's runs bucket is known, since
	// that is where the mark goes. "" means this run neither made nor
	// confirmed a resumed project, and then there is no fact to record: every
	// ordinary run of an existing installation — fugaro's own, belong, the
	// owner's — comes through here with it empty.
	if r.res.Created == "" && r.res.Adopted == "" && r.resumedCreation != "" && !r.resumeConfirmed && e.c != nil && r.res.Outputs != nil && r.res.Outputs.RunsBucket != "" {
		r.resumeConfirmed = r.confirmResumedMark()
	}
	created := r.creation()
	// made is how the project became Fugaro's, for the sentences below: the
	// same word confirmResumedMark uses for the two kinds of resume. noun is
	// the same fact as the thing a run resumes, which those sentences need
	// ("resumed the creation of", "resumed the adoption of").
	made, noun := "created", "creation"
	if r.res.Adopted != "" || r.resumedCreation == infra.AdoptedLabelValue {
		made, noun = "adopted", "adoption"
	}
	if created == "" {
		// This run made no project Fugaro's, so there is no fact to record.
		// Nothing is said: every way here is one the run's own output already
		// names (a step left for the person, a stage that stopped), and there
		// is no flag left whose promise a reader has to be told was not kept
		// (R3, D2214).
		return
	}
	if e.c == nil {
		r.warn(fmt.Sprintf("project %s is not marked as managed yet: this run stopped before its installation was set up (at the billing step, or earlier), and the mark goes in the installation's runs bucket. It is marked automatically when you rerun fugaro setup once billing is linked", created))
		return
	}
	if created != r.gcpProject {
		r.warn(fmt.Sprintf("this run created project %s but installs into %s: neither is marked as managed", created, r.gcpProject))
		return
	}
	bucket := ""
	if r.res.Outputs != nil {
		bucket = r.res.Outputs.RunsBucket
	}
	if bucket == "" {
		r.warn(fmt.Sprintf("project %s was %s but the runs bucket it would be marked in is not known in this run (the installation did not finish): it is not marked, so nothing is skipped for it until it is", created, made))
		return
	}
	// The bucket must be the project's own, under the default name, for the
	// same reason init's owner() refuses any other (initEngine.owner in init_review.go): a
	// custom --runs-bucket would take the marker where the read of Task 0.2
	// does not look — owner() reads fugaro-runs-<project>, and Task 0.2's
	// IsManaged locates the bucket the same way. A marker in a custom bucket
	// is the fail-closed direction and still a silently unmanaged project,
	// so this writes only into the name the read knows and says which name
	// it found instead.
	if want := "fugaro-runs-" + created; bucket != want {
		r.warn(fmt.Sprintf("project %s was %s but its runs bucket is %s, not %s: it is not marked as managed, because the marker is only read from the default bucket name", created, made, bucket, want))
		return
	}
	// The number is what makes the marker about this project and not about a
	// bucket of the same name in someone else's project (managed.WriteMarker
	// checks the bucket against it).
	// The amount EVERY creating run records, and nothing else (T2a and T2c of
	// docs/managed-flag-ergonomics, D2212, D2214): the budget is a fact of the
	// run that creates the project, not of any flag — it is what a later run
	// and the carry read the alert by (R5, R7), and a creation that recorded
	// none leaves an alert with nothing to keep it by. The figures are the run's own where it has
	// any and the defaults where it does not (budgetFigures); the
	// installation's own block carries the same ones, unless the run linked no
	// account, and then it carries none at all (installOptionsCarrying). No
	// bound on the billable image builds is passed and none is asked for: the
	// count is gone from the marker (D1543).
	amount, currency := r.o.budgetFigures()
	budget := &managed.Budget{Amount: amount, Currency: currency}
	// The one command that adds the alert where this run created none: a
	// budget is an alert on a billing account (D2216), and a creating run that
	// linked none has an amount and a currency but no account to put them on.
	// The amount is recorded above either way, so the command is the whole of
	// what is left for the owner — and it is said here as well as at the
	// wizard's own line, because the runs that reach here asked nothing (a
	// project that is already there keeps the budget its own, askBudget) or
	// nobody could answer them. A run that paused at billing and answered the
	// question at its resume prints both (settleBudget): the same amount, once
	// as what the installation's variables do not carry and once as what adds
	// the alert.
	// r.budgetAccount is the account this run's variables carry the alert on,
	// so its absence is exactly the alert's absence: the review reads the same
	// field to admit the plan's budget resource.
	if r.budgetAccount == "" {
		r.warn(fmt.Sprintf("no billing account was given, so no alert was created: add it with `fugaro update --budget %d --budget-currency %s --billing-account <id>`", amount, currency))
	}
	number, err := infra.ProjectNumber(ctx, e.c, created)
	if err == nil {
		err = managed.WriteMarker(ctx, e.c.Storage, bucket, created, r.gcpProject, number, budget)
	}
	fact := err == nil
	// The first half is on disk from here on, and a caller that acts on what
	// this run did (fugaro restore) has to tell it from the whole mark: the
	// object without the label is a project the read answers "not managed"
	// for, and it is a project an owner-run label away from being complete.
	if fact {
		if c := r.o.created; c != nil {
			c.Fact = true
		}
	}
	// The other half of the same fact, in the same step and on the same
	// values: the fugaro_managed label on the project itself (Task 3.0).
	// Both or neither — a project with the object and no label is not
	// managed to the read (managed.readFact requires both), so a run that
	// wrote one and not the other has not marked the project and must not
	// say it did. The two are one operator-run step, which is the whole
	// reason they are here rather than spread across two: the writers of
	// either are this run and the owner's own `fugaro managed flag` (Task
	// 6.1), both on the operator's own credentials before a person, and
	// neither a coding agent's session (which cannot create a project at
	// all — projectStage.Apply needs a terminal and a typed confirmation)
	// nor `fugaro managed apply`, which only reads, reaches one.
	//
	// The label is written for every managed creation, as it has been since
	// the mark had two halves: while managed projects were off
	// (managedDeployerShipped, false until 0.10.0) this step was skipped, and
	// 0.10.0 is the release that made a project this run created read as
	// managed again.
	if err == nil {
		err = managed.WriteManagedLabel(ctx, e.c.CRM, created, r.gcpProject)
	}
	marked := err == nil
	switch {
	case marked:
		if c := r.o.created; c != nil {
			c.Marked = true
		}
		how := "this run created"
		switch {
		case r.res.Adopted != "":
			how = "this run adopted"
		case r.res.Created == "":
			how = "this run resumed the " + noun + " of"
		}
		fmt.Fprintf(r.w, "recorded that %s project %s: it is Fugaro-managed (gs://%s/%s, labelled %s=%s)\n", how, created, bucket, managed.MarkerObject, managed.ProjectLabelKey, managed.ProjectLabelValue)
	case fact:
		// The half-written mark: the object landed and the label did not.
		// What completes it is an owner's own command, and which one depends
		// on what the object records — the split restore's own refusal draws
		// (restore.go): the flag replaces a fact that records no amount and
		// writes both halves in one command, while the fact a creating run
		// writes already records one, no command of ours rewrites a fact that
		// does, and there the label goes on the project itself. The
		// warning this replaced gave both halves to the creating run alone
		// and offered the flag for both states, which for the second refuses.
		r.warn(fmt.Sprintf("project %s was %s but not marked as managed (%v): gs://%s/%s holds the creation fact and the project does not carry the label %s=%s, and the read requires both, so nothing is skipped for it. What completes the mark is the owner's own command at their terminal, and which one depends on what the object records: `fugaro managed flag` replaces a creation fact that records no amount, writing the amount and the label in the same command, while a fact that already records one is replaced by no command of ours — for it the label goes on the project itself (gcloud projects update %s --update-labels %s=%s), the backfill docs/managed-projects/spec.md carries", created, made, err, bucket, managed.MarkerObject, managed.ProjectLabelKey, managed.ProjectLabelValue, created, managed.ProjectLabelKey, managed.ProjectLabelValue))
	default:
		// Nothing of the fact is there, so the read answers "not managed"
		// for a project no half of it describes. The flag is still the way
		// out: it writes the object where none exists as readily as it
		// replaces the version-1 one (managed.writeFlag), on the owner's own
		// credentials at their terminal, and a later run of ours cannot —
		// this function returns above for every run that creates no project.
		r.warn(fmt.Sprintf("project %s was %s but not marked as managed (%v): gs://%s/%s was not written and the project carries no %s=%s label, and the read requires both, so nothing is skipped for it. No later run of ours writes either half — a run that creates no project records nothing — and the mark is completed by the owner's own command at their terminal: `fugaro managed flag` writes the creation fact and the label in the same command", created, made, err, bucket, managed.MarkerObject, managed.ProjectLabelKey, managed.ProjectLabelValue))
	}

	// D77's state bucket, the other half of what a managed project needs
	// before an apply can run under the deployer: the state of the
	// agent-authored root lives in a bucket of its own, and the deployer's
	// read and write are bound there and the operators' read beside them
	// (internal/managed/statebucket.go: OperatorStateRole, without which the
	// apply's inventory read is denied for every operator). It
	// belongs here for the same reason the marker does: it is setup on the
	// operator's own credentials, by the run that creates the project, and no
	// other command in the tree writes it. "The creation" here is every
	// project this run creates — the step is not gated on anything, for the
	// reason the paragraph below gives for the mark. The region is the
	// installation's, so the managed state sits where
	// the rest of the project's storage does. Like the marker, this never changes
	// the outcome of the run — a project that is marked but has no state
	// bucket is the fail-closed direction (a managed apply finds nowhere to
	// keep its state and says so, rather than writing it somewhere else).
	//
	// It is not gated on the mark above, and a run whose label write failed
	// reaches it: this step is what an apply under the deployer needs, this
	// function is its one writer in the tree, and no later run gets here — a
	// run that creates no project returns before it. Skipping it because the
	// marks are half-written would take with it the one step nothing later can
	// take, on the very paths the warning above sends a person to, which end
	// in a managed apply.
	what := "was created"
	if marked {
		what = "was created and marked as Fugaro-managed"
	}
	if err := managedmode.EnsureManagedStateBucket(ctx, managedmode.InfraStore{Clients: e.c}, created, e.spec.Region, e.spec.Operators); err != nil {
		r.warn(fmt.Sprintf("project %s %s, but its managed state bucket was not set up (%v): a managed apply has nowhere to keep its state until an owner-run command sets it up", created, what, err))
		return
	}
	// The operators are named in the sentence as well as bound: the read the
	// binding exists for is theirs (the whole-project inventory, Task 4.5),
	// and a run that bound them silently would leave the operator who later
	// sees the fallback with nothing to trace it to.
	fmt.Fprintf(r.w, "set up the managed state bucket gs://%s and bound the deployer (%s) and the operators (%s) to it\n",
		managedmode.ManagedStateBucketName(created), managedmode.DeployerStateRole, managedmode.OperatorStateRole)
}

// checkEnv refuses an environment that would point Terraform or the
// Google tools elsewhere (preflight.Environment, shared with fugaro
// doctor), and finds terraform. It prints the local config's warnings once
// it passes.
func (r *initRun) checkEnv(lc *localcfg.Config) (string, error) {
	if err := refuseHostileEnv(lc); err != nil {
		return "", err
	}
	bin, err := exec.LookPath("terraform")
	if err != nil {
		return "", userErr("%s needs terraform (>= 1.9, < 2) on PATH: %v", r.o.doorProgram(), err)
	}
	r.tfBin = bin
	for _, w := range lc.Warnings() {
		r.warn(w)
	}
	// The prices this config writes below the marketplace's, in the same place
	// and for the same reason as its own warnings above: this is where the one
	// command the owner runs says what it read in their file, once, before the
	// stages that act on it. Nothing is refused — a price below the cheapest
	// endpoint the catalog prices the model at is the owner's to hold — and the
	// model_prices stage beside those stages is where the file's key names are
	// brought up to date (update_model_prices.go, SA4.2).
	for _, w := range modelPriceUndercuts(lc) {
		r.warn(w)
	}
	return bin, nil
}

func refuseHostileEnv(lc *localcfg.Config) error {
	for _, c := range preflight.Environment(os.Getenv, lc.GCPProject) {
		if !c.OK {
			return userErr("%s; %s", c.Problem, c.Fix)
		}
	}
	return nil
}

// gateTerraform refuses a missing or unsupported terraform. The doors that
// always run terraform ask it before the update lease, which is a cloud write.
func (r *initRun) gateTerraform() error {
	if r.o.printVars || r.o.publishConfig {
		return nil
	}
	if r.tfBin == "" {
		bin, err := exec.LookPath("terraform")
		if err != nil {
			return userErr("%s needs terraform (>= 1.9, < 2) on PATH: %v", r.o.doorProgram(), err)
		}
		r.tfBin = bin
	}
	_, err := r.terraformVersion()
	return err
}

// cosignOnPath is a variable so the hermetic runs, which verify through a fake,
// do not need a cosign binary.
var cosignOnPath = func() bool { return basepin.CosignPath() != "" }

// gateCosign refuses, before any write, a run that will verify the credentials
// service's image with no cosign on PATH: the service this machine's config
// records is then left out of the plan and the update fails mid-way. A run that
// resolves nothing (an agent's session, a development build, a tfvars already
// on this release's image) and a machine that never had the service pass.
func (r *initRun) gateCosign(lc *localcfg.Config) error {
	ver := releaseVersion()
	if ver == "" || (lc.CredentialsService == nil && lc.Intake == nil) || agentMarker(os.Getenv, r.stdinTerminal()) != "" || cosignOnPath() {
		return nil
	}
	if doc, _, err := installationCredentialsImage(lc); err == nil && doc != nil {
		if stale, err := servicesImageStale(ver, doc); err == nil && !stale {
			return nil
		}
	}
	fix := "install cosign"
	if runtime.GOOS == "darwin" {
		fix = "brew install cosign"
	}
	return userErr("%s verifies the credentials service's image and cosign is not on PATH: %s, then run it again; nothing was changed", r.o.doorProgram(), fix)
}

// terraform prepares the workdir dir for root and a terraform that runs
// there, with the allowlisted environment.
func (r *initRun) terraform(bin, dir, root string) (*infra.Workdir, *tf.TF, error) {
	wd, err := infra.PrepareWorkdir(dir, root)
	if err != nil {
		return nil, nil, userErr("the Terraform workdir: %v", err)
	}
	return r.terraformAt(bin, wd)
}

// repoRootTerraform opens the workdir of a repository's own Terraform root —
// the root ground-rules UO6 deleted from this binary — and a terraform that
// runs there.
//
// The tree is not rebuilt: it is the copy the release behind left in the
// workdir (infra.ReuseWorkdir), which is exactly the configuration that
// repository's state was applied with. Two paths still reach it, both of them
// about a root that release applied: the retirement of that root
// (retireSharedRoot), and --forget of a repository no profile admits
// (forgetRepo). Nothing else touches a repository root any more, and a run
// with nothing to retire or forget never opens one.
//
// A workdir that holds no tree is a machine that never ran that release for
// this repository. The retirement no longer stops there: it retires the root
// from the state alone, through a root of this release's own
// (repoDestroyTerraform, #5124). --forget has no such second reader -- a
// rollback this machine cannot make stops and names the object to remove by
// hand (D3457).
func (r *initRun) repoRootTerraform(bin, dir string) (*infra.Workdir, *tf.TF, error) {
	wd, err := infra.ReuseWorkdir(dir, "repo")
	if err != nil {
		return nil, nil, userErr("the repository's own Terraform root: %w", err)
	}
	return r.terraformAt(bin, wd)
}

// repoDestroyTerraform is the second reader of a repository's own root: the
// destroy-only root this run prepares when the machine holds no copy of the tree
// the state was applied with (infra.PrepareRepoDestroyWorkdir, #5124), and a
// terraform that runs in it. It is written below the repository's workdir and
// never into gcp/roots/repo, so ReuseWorkdir's own copy — the one the release
// behind left — stays the only thing that seam opens.
func (r *initRun) repoDestroyTerraform(bin, dir string, spec infra.RepoSpec) (*infra.Workdir, *tf.TF, error) {
	wd, err := infra.PrepareRepoDestroyWorkdir(dir, spec.GCPProject, spec.Region)
	if err != nil {
		return nil, nil, userErr("the destroy-only root for the repository's own state: %v", err)
	}
	return r.terraformAt(bin, wd)
}

// terraformAt is a terraform that runs in the workdir wd, with the allowlisted
// environment.
func (r *initRun) terraformAt(bin string, wd *infra.Workdir) (*infra.Workdir, *tf.TF, error) {
	cache, err := infra.PluginCache(os.Getenv)
	if err != nil {
		return nil, nil, userErr("%v", err)
	}
	env, err := tf.Env(os.Environ(), wd.Dir, cache)
	if err != nil {
		return nil, nil, userErr("%v", err)
	}
	t, err := tf.New(bin, wd.Root, env)
	if err != nil {
		var ee *tf.ExitError
		if errors.As(err, &ee) {
			return nil, nil, remote(err)
		}
		return nil, nil, userErr("%v", err)
	}
	t.Out = r.progress()
	// Every Terraform command of a run that holds the project's update lease
	// is run under it (D3478): the guard refuses to start one the lease is
	// gone under — the command in hand finishes, and nothing new begins — and
	// the state-lock timeout is the lease's own, with a liveness line while
	// Terraform waits for a lock (UP1b). A run without the lease is every
	// other command: the guard is nil, the timeout stays the default 60s, and
	// no line is printed.
	t.Guard = r.leaseHeld
	if r.lease != nil {
		t.LockTimeout = updateLeaseStateLockTimeout
		t.LockWait = func(line string) { fmt.Fprintln(r.notes(), line) }
	}
	return wd, t, nil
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

// gcpOptions are the Google API options of lc's project and endpoints.
func gcpOptions(lc *localcfg.Config) gcp.Options {
	return gcp.Options{GCPProject: lc.GCPProject, Region: lc.Region, Endpoints: gcp.Endpoints{
		Run: lc.Endpoints.Run, Logging: lc.Endpoints.Logging, SecretManager: lc.Endpoints.SecretManager, CloudBuild: lc.Endpoints.CloudBuild,
		NoAuth: lc.Endpoints.NoAuth}}
}

// quotaOptions are gcpOptions with quota as the project the calls are
// billed to.
func quotaOptions(lc *localcfg.Config, quota string) gcp.Options {
	o := gcpOptions(lc)
	o.GCPProject = quota
	return o
}

func newInitClients(ctx context.Context, lc *localcfg.Config) (*infra.Clients, error) {
	return newInitClientsFor(ctx, lc, lc.GCPProject)
}

// newInitClientsFor is newInitClients with quota as the quota project of
// the calls.
func newInitClientsFor(ctx context.Context, lc *localcfg.Config, quota string) (*infra.Clients, error) {
	c, err := infra.NewClients(ctx, quotaOptions(lc, quota),
		infra.Endpoints{IAM: lc.Endpoints.IAM, ArtifactRegistry: lc.Endpoints.ArtifactRegistry,
			Storage: lc.Endpoints.Storage, ResourceManager: lc.Endpoints.ResourceManager, Scheduler: lc.Endpoints.CloudScheduler,
			ServiceUsage: lc.Endpoints.ServiceUsage, Billing: lc.Endpoints.CloudBilling, FirebaseDatabase: lc.Endpoints.FirebaseDatabase, APIKeys: lc.Endpoints.APIKeys})
	if err != nil {
		return nil, remote(err)
	}
	return c, nil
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
	return managed.DefaultBudgetAmount, managed.DefaultBudgetCurrency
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

// setProject records lc's project: its GCP ID for the Google calls, its
// name for the account and the confirmations.
func (r *initRun) setProject(lc *localcfg.Config) {
	r.pullAgentView(lc)
	r.lc = lc
	r.gcpProject, r.projectName, r.region = lc.GCPProject, lc.Name, lc.Region
	r.res.Project, r.res.GCPProject = lc.Name, lc.GCPProject
}

// loadInitConfig selects the project config (localcfg.Select, as the
// converge does: a missing one is to be created) with --gcp-project, --region and
// --runs-bucket applied; without one, it starts a new one,
// projects/<name>.yaml, from --name (else the name that selected it, such
// as the checkout's project:), --gcp-project and --region. A --name that
// is not an existing project's name (even beside one config) is such a first
// run; the selected config's own name is accepted, and a selector that already
// named another project (checkout, --config) refuses a different --name. old is the file's content (nil when there is
// none).
func loadInitConfig(ctx context.Context, o *initOptions) (lc *localcfg.Config, path string, old []byte, err error) {
	co, err := checkoutProject(ctx, "")
	if err != nil {
		return nil, "", nil, err
	}
	if co != nil {
		// The hint, read here where the selection already read this checkout
		// and not by a stage (R10).
		if oi, ok := readOrigin(ctx, co.Root); ok {
			o.repoHint = oi.Repo
		}
	}
	sel, lc, err := selectNamed(o.cloud, co, true, o.name)
	if err != nil {
		return nil, "", nil, err
	}
	if err := refuseSharedWrite(sel); err != nil {
		return nil, "", nil, err
	}
	if lc != nil {
		// A config to be created is announced once it exists, below. The
		// installation's own region is read before the announcement, which
		// applies the typed one: it is what the typed one is refused against.
		own := lc.Region
		if err := announce(o.cloud, sel, lc); err != nil {
			return nil, "", nil, err
		}
		if err := refuseAnotherRegion(o, own); err != nil {
			return nil, "", nil, err
		}
	}
	name := sel.Name
	if o.name != "" && name != "" && o.name != name {
		switch sel.From {
		case "checkout":
			return nil, "", nil, userErr("this checkout belongs to project %s; --name says %s", name, o.name)
		}
		return nil, "", nil, userErr("%s selects project %s; --name says %s (renaming a project isn't supported)", sel.From, name, o.name)
	}
	created := false // this run starts the config, so its region is not written anywhere yet
	if lc != nil {
		path = sel.Path
		if old, err = localcfg.ReadConfigFile(path); err != nil {
			return nil, "", nil, userErr("reading the project config: %v", err)
		}
	} else {
		name = cmp.Or(name, o.name)
		if name == "" && o.configOnly {
			// --config-only takes the name from the installation's
			// outputs (nameFromOutputs), so the config starts without one.
			if o.cloud.gcpProject == "" || o.cloud.region == "" {
				return nil, "", nil, userErr("there is no project config yet: pass --gcp-project and --region (the project's name comes from the installation), or --name")
			}
			lc, err = newProjectConfig("pending", o.cloud.gcpProject, o.cloud.region)
			if err != nil {
				return nil, "", nil, userErr("--gcp-project/--region: %v", err)
			}
			lc.Name = ""
			if o.runsBucket != "" {
				lc.RunsBucket = o.runsBucket
			}
			return lc, "", nil, checkNewRegion(ctx, o, lc)
		}
		created = true
		switch {
		case name == "":
			return nil, "", nil, userErr("there is no project config yet: pass --name <name> (the project's name), --gcp-project and --region to create one")
		case !config.ProjectNameRE.MatchString(name):
			return nil, "", nil, userErr("--name %q is not a project name (1 to 40 of a-z, 0-9 and '-', starting and ending with a letter or digit)", name)
		case o.cloud.gcpProject == "" || o.cloud.region == "":
			return nil, "", nil, userErr("there is no project config for %s yet: pass --gcp-project and --region to create one", name)
		}
		if path = sel.Path; path == "" {
			if path, err = localcfg.ProjectPath(os.Getenv, name); err != nil {
				return nil, "", nil, userErr("%v", err)
			}
		}
		lc, err = newProjectConfig(name, o.cloud.gcpProject, o.cloud.region)
		if err != nil {
			return nil, "", nil, userErr("--name/--gcp-project/--region: %v", err)
		}
		if err := announce(o.cloud, sel, lc); err != nil {
			return nil, "", nil, err
		}
	}
	if o.runsBucket != "" {
		lc.RunsBucket = o.runsBucket
		if lc.Bucket != "" && lc.Bucket != "gs://"+o.runsBucket {
			return nil, "", nil, userErr("--runs-bucket %s is not the local config's bucket_url %s", o.runsBucket, lc.Bucket)
		}
	}
	if created {
		// After --runs-bucket, which says which bucket this installation's is.
		if err := checkNewRegion(ctx, o, lc); err != nil {
			return nil, "", nil, err
		}
	}
	return lc, path, old, nil
}

// newProjectConfig is the first project config of a name: built as a
// value, so nothing a flag holds can become YAML syntax, and then run
// through the same parse and validation as a file.
func newProjectConfig(name, gcpProject, region string) (*localcfg.Config, error) {
	data, err := (&localcfg.Config{
		Version: 1, Name: name, GCPProject: gcpProject, Region: region, RunsBucket: "fugaro-runs-" + gcpProject,
	}).Marshal()
	if err != nil {
		return nil, err
	}
	return localcfg.Parse(data)
}

// installOptions is the installation's spec from the local config and the
// flags. Discovery sets whether the legacy registry is adopted.
func installOptions(o *initOptions, lc *localcfg.Config) (infra.InstallationSpec, error) {
	opts := infra.InstallOptions{
		StateBucket:     o.stateBucket,
		AlertEmail:      o.alertEmail,
		RegistryCleanup: cmp.Or(o.registryCleanup, lc.Terraform.RegistryCleanup),
		NoLogIsolation:  o.noLogIsolation || lc.Terraform.NoLogIsolation,
		// The node the run read, when it read one (settlePublishedCatalog):
		// the profile jobs are composed from the effective catalog, so the job
		// set this spec declares is the one the launcher places runs on (F13).
		PublishedPolicy: o.publishedPolicy,
	}
	if o.operatorsChanged {
		opts.Launchers = append([]string{}, o.operators...)
	}
	if o.adminsChanged {
		opts.Operators = append([]string{}, o.admins...)
	}
	// The installation carries the history account (and, once it can, the
	// sweeper's job) from the first --firebase-project on, and a plain fugaro update
	// keeps them while the config records the Firebase project.
	opts.BudgetBackend = o.firebase != "" || lc.Terraform.BudgetBackend || (lc.Budget != nil && lc.Budget.FirebaseProject != "")
	// The coordinator is the owner's opt-in and nothing else's: this run's
	// --coordinator, or a local config that recorded an earlier one.
	opts.Coordinator = o.coordinator || lc.Terraform.Coordinator
	// The installation's budget block: the one place the run's figures become a
	// resource. A creating run has figures even where it was told none (T2a of
	// docs/managed-flag-ergonomics, D2212) — and it composes the block only
	// where it has an account to put the alert on, because a block with an
	// empty account is one the module's own validation refuses and one the
	// carry reads as an amount that must be completed. A run with no account
	// records the amount in the creation fact and says what adds the alert
	// (markCreated, D2216). Every other run is unchanged: the flags' own
	// figures, or none, and a --budget with no --billing-account is completed
	// from the installation's state (explicitBudgetAccount, R7).
	switch {
	case !o.createProject:
		if o.budget > 0 {
			opts.Budget = &infra.Budget{BillingAccount: o.billingAccount, Amount: o.budget, CurrencyCode: o.budgetCurrency}
		}
	case o.creationBudgetAccount() != "":
		amount, currency := o.budgetFigures()
		opts.Budget = &infra.Budget{BillingAccount: o.creationBudgetAccount(), Amount: amount, CurrencyCode: currency}
	}
	opts.ReportsPaused, opts.CatalogCheckPaused = jobsPaused(lc)
	spec, err := infra.Installation(lc, opts)
	if err != nil {
		return infra.InstallationSpec{}, initErr(err)
	}
	if o.createProject {
		// The gate is the run's creation of this installation's project, and
		// not --create-project's spelling of it: settleCreation sets the same
		// field on every first run of `setup`, whose creation no flag names,
		// and every project a creating run makes Fugaro's is managed
		// (markCreated records the fact and the label whichever flags were
		// passed, T2a) — so the run that creates without saying so is held to
		// the managed project's one rule about the state bucket exactly as one
		// that passes the flag is. The check reads the RESOLVED name:
		// --state-bucket and the project config are both inputs to it
		// (infra.Installation's firstOf), so it is here rather than on the
		// flag alone.
		if err := checkManagedStateBucket(spec); err != nil {
			return infra.InstallationSpec{}, err
		}
	}
	return spec, nil
}

// jobsPaused is the project layer's jobs: block (R13) as the installation's
// options take it: whether each of the project's two scheduled jobs is stopped.
// A file this run can read gives both values — the ones the layer states, and
// each job's own default where it states nothing (config.Jobs, D3444: the
// reports job stopped, the catalog check running) — and a file it cannot read
// gives none at all, which infra.InstallOptions reads as those same defaults.
//
// It reads the LOCAL layer file — the one the owner edits and the run's layer
// stage publishes — because the installation stage runs before that stage and
// this is the only copy readable without the runs bucket. Having no value along
// every other way — no file, a file this CLI does not read (a symlink, an
// oversized one), a file that does not parse — is the defaults, not an answer
// of its own. An unreadable file is not silently accepted as an answer — it is
// not an answer at all, and the layer stage refuses it moments later with the
// message that names it — and the value a schedule takes by accident may be
// neither one: the job's own default is the figure its schedule was designed
// around.
//
// The installation's own apply does not stop at that silence: where this run's
// layer stage will not leave the local file's bytes in place — the file is not
// there and is seeded from the published object, or it is stale and is
// re-seeded from it (D854) — the published object is the project's answer, and
// publishedJobsPaused takes it, because that stage runs after this one.
func jobsPaused(lc *localcfg.Config) (*bool, *bool) {
	path, err := localcfg.ReposFile(os.Getenv, lc.Name)
	if err != nil {
		return nil, nil
	}
	data, err := readReposFile(path)
	if err != nil {
		return nil, nil
	}
	l, ps := projectLayerProblems(data, lc)
	if len(ps) > 0 || l == nil {
		return nil, nil
	}
	reports, catalog := l.ReportsPaused(), l.CatalogCheckPaused()
	return &reports, &catalog
}

// publishedJobsPaused completes the installation's jobs: state from the
// published project layer, for the runs whose layer stage does not leave the
// local file's own bytes in place: the stage seeds a file that is not there
// FROM that object, and re-seeds one the object has moved past (D854's stale
// state), and it runs after the installation stage. Without this, a `fugaro
// update` on either machine would apply the defaults of a file that is not the
// project's answer and run or stop a schedule the published layer answers
// otherwise, until the next update.
//
// Which of the two files this run leaves in place is the layer stage's own
// decision, so it is the stage's own reading that answers it here (layerPlanFor)
// rather than a second rule that could drift from it. Every other state — the
// file is published as it stands, or it already is the published layer —
// settles the question by itself, whatever it says: silence in the file the
// stage publishes is each job's own default, and nothing the published object
// says may overrule it. A bucket that cannot be read, a layer this CLI does not
// read and a spec that carries neither of the scheduled jobs all leave the spec
// exactly as installOptions built it — the layer's silence, which is each job's
// own default — and the layer stage names the read that failed a moment later.
//
// Both jobs are corrected together, and the read is one: jobs.catalog_check and
// jobs.reports are two keys of one object, so a run that has to ask the bucket
// asks it once and takes both answers from the same document.
func (r *initRun) publishedJobsPaused(ctx context.Context, lc *localcfg.Config, spec infra.InstallationSpec) infra.InstallationSpec {
	if spec.CatalogCheck == nil && spec.Reports == nil {
		return spec
	}
	// No rigor answer is passed: what this reads is the PUBLISHED layer's own
	// catalog check, and the wizard's answer is a mode this run is about to
	// write into the local file, which no published object carries (task W).
	p, err := layerPlanFor(withConfigPin(ctx, r.pin), lc, "")
	if err != nil || p.skip != "" {
		return spec
	}
	doc := p.published
	switch {
	case p.stale != nil || p.seed:
	case p.publish && p.pubExists && mergedLayerPending(p):
		doc = mergedLayerForJobs(ctx, lc, p)
	default:
		return spec
	}
	l, ps := projectLayerProblems(doc, lc)
	if len(ps) > 0 || l == nil {
		return spec
	}
	if spec.CatalogCheck != nil {
		spec.CatalogCheck.Paused = l.CatalogCheckPaused()
	}
	if spec.Reports != nil {
		spec.Reports.Paused = l.ReportsPaused()
	}
	return spec
}

// mergedLayerPending: the layer stage will merge this file with the object
// (D4091), because the generation the file was written from is behind.
func mergedLayerPending(p *layerPlan) bool {
	rec, err := strconv.ParseInt(p.recorded, 10, 64)
	return err == nil && p.gen != 0 && rec != p.gen && !bytes.Equal(p.local, p.published)
}

// mergedLayerForJobs is the layer the stage's three-way merge will publish, so
// a key this file did not change takes the published value. Where the base or
// the merge cannot be had, the keys conflict or the merged layer is invalid,
// the published layer answers: a stopped schedule must not run. The stage then
// refuses, or publishes this file's value under apply --ours, which the
// installation stage, running before it, cannot know.
func mergedLayerForJobs(ctx context.Context, lc *localcfg.Config, p *layerPlan) []byte {
	base, err := strconv.ParseInt(p.recorded, 10, 64)
	if err != nil {
		return p.published
	}
	b, err := openRecordBucket(ctx, p.url)
	if err != nil {
		return p.published
	}
	defer b.Close()
	rctx, cancel := context.WithTimeout(ctx, layerBucketTimeout)
	defer cancel()
	old, err := readBaseGeneration(rctx, b, config.ReposKey, base)
	if err != nil {
		return p.published
	}
	res, err := configmerge.Merge3(old, p.local, p.published)
	if err != nil || len(res.Conflicts) > 0 {
		return p.published
	}
	if _, ps := projectLayerProblems(res.Merged, lc); len(ps) > 0 {
		return p.published
	}
	return res.Merged
}

// checkManagedStateBucket refuses a managed creation whose installation state
// would live anywhere but gs://fugaro-tfstate-<gcp-project>.
//
// Why a managed creation may not choose its state bucket (Task 4.5, design
// D59): the managed apply reads what the installation's own Terraform accounts
// for out of that bucket BY ITS DERIVED NAME — managedAccounted lists
// fugaro-tfstate-<gcp_project> and D77's fugaro-managed-tfstate-<gcp_project>,
// and neither is taken from a flag or from the project's config, because a
// bucket a caller could name is a bucket this program would believe instead of
// the project's own. The whole-project inventory compares that read against
// what the project holds, and a state it cannot read is CauseStateUnread: every
// managed apply of the project would fall back to the typed confirmation it
// was created to be free of, and an agent's run would stop there rather than
// apply. So a managed project whose state sits in a bucket the read does not
// name is a project whose managed case never happens, and the run that would
// create one is refused here, before anything is created, rather than left to
// be discovered by an apply that always asks.
//
// The refusal covers both spellings of the same decision — --state-bucket on
// the command line and terraform.state_bucket in the project's config — because
// it reads the resolved spec, which is the value the creation would actually
// use, and it says so: the fix is where the value comes from, and not "create
// the project unmanaged instead" — there is no such creation to take, since
// every project a run creates is managed now (D2214) — nor "flag it managed
// later": the flag refuses a project whose config records another bucket for
// this same reason (managedFlag's own check), so a run sent that way would
// arrive at the same refusal one command later, with a project created in the
// meantime. It is the rule the neighbouring managed paths keep: `fugaro managed
// flag` refuses a project whose runs bucket or whose state bucket is not the
// derived name, and `fugaro restore` refuses to restore into a state bucket
// that is not this project's own.
func checkManagedStateBucket(spec infra.InstallationSpec) error {
	want := managedmode.InstallationsStateBucket(spec.Project)
	if spec.StateBucket == want {
		return nil
	}
	return userErr("a managed project's Terraform state must live in gs://%s, and this creation would put it in gs://%s: the managed apply reads the installation's state out of that bucket by its derived name — the name is a function of the GCP project and is never taken from a flag or from the project's config — so state kept anywhere else reads as state that could not be read at all, and every managed apply of %s would fall back to the typed confirmation the project was created to be free of. Fix it where the value comes from: drop --state-bucket, and terraform.state_bucket from the project config, which is what a creation that passes no flag resolves (fugaro managed flag refuses a project whose config records another bucket, for the same reason)",
		want, spec.StateBucket, spec.FugaroProject)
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
	if r.gateStandsIn() {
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
	fmt.Fprintf(r.w, "⚠ CONFIRM (project %s, GCP project %s): %s\n", r.projectName, r.gcpProject, what)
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

// resourceManager makes sure the project's number can be read, which
// discovery and the state bucket check need before any apply. When the
// Cloud Resource Manager API is disabled (a fresh project: Terraform would
// enable it only in the apply), it offers to enable it through Service
// Usage, after its own confirmation (typed, under --plan-only: never --yes). Without a
// terminal and without --yes it refuses with the gcloud command that does
// it. Once enabled, it rereads the number until the enable propagates.
func (r *initRun) resourceManager(ctx context.Context, c *infra.Clients) error {
	_, err := infra.ProjectNumber(ctx, c, r.gcpProject)
	var sd *infra.ServiceDisabledError
	if !errors.As(err, &sd) {
		return initErr(err)
	}
	command := "gcloud services enable " + infra.ServiceResourceManager + " --project " + quoteWord(r.gcpProject)
	ok, err := r.askOrdinary("enables the Cloud Resource Manager API ("+infra.ServiceResourceManager+"), which is disabled: "+r.o.doorProgram()+" reads the project's number through it before Terraform enables it (free, and nothing fugaro does disables it again)", "")
	if err != nil {
		return err
	}
	if !ok {
		return userErr("%s; enable the Cloud Resource Manager API yourself with %s and rerun; "+r.o.doorProgram()+" needs it to read the project's number. Nothing was enabled or applied",
			r.unconfirmedWhy(), command)
	}
	stderr := r.cmd.ErrOrStderr()
	fmt.Fprintf(stderr, "enabling %s in %s...\n", infra.ServiceResourceManager, r.gcpProject)
	if err := infra.EnableService(ctx, c, r.gcpProject, infra.ServiceResourceManager); err != nil {
		return remote(fmt.Errorf("%w; enable it with %s and rerun", err, command))
	}
	r.res.Enabled = append(r.res.Enabled, infra.ServiceResourceManager)
	fmt.Fprintf(r.w, "enabled %s in %s\n", infra.ServiceResourceManager, r.gcpProject)
	for i := 0; ; i++ {
		_, err := infra.ProjectNumber(ctx, c, r.gcpProject)
		if !errors.As(err, &sd) {
			return initErr(err)
		}
		if i == len(infra.PropagationRetries) {
			break
		}
		wait := infra.PropagationRetries[i]
		fmt.Fprintf(stderr, "waiting for the Cloud Resource Manager API to answer while the enable propagates (%d of %d, next try in %s)\n", i+1, len(infra.PropagationRetries), wait)
		select {
		case <-ctx.Done():
			return remote(ctx.Err())
		case <-time.After(wait):
		}
	}
	return remote(fmt.Errorf("%s was enabled in %s but still answers SERVICE_DISABLED: the enable is still propagating; rerun "+r.o.doorProgram()+" in a few minutes", infra.ServiceResourceManager, r.gcpProject))
}

// guard is tf.Guard at init's call sites, plus the two things a plan needs
// beside the class rule: the removals this step makes on purpose, and the jobs
// an execution is in flight on.
//
// own are the removals the calling step makes and admits: the addresses the
// installation or repository root no longer declares and this run retires, the
// launcher grants the hardening deletes and the upgrade re-creates, the
// launcher-does-not-mint switch's own rows, and the log isolation's deletes for
// --forget. Every one of them is a change the SAME step writes again or a
// removal the command is the whole of, so they are not approvals of a class the
// guard refuses — they are taken out of the plan the class rule reads
// (tf.WithoutRemovals) and nothing else is. No flag reaches them any more:
// --allow-delete is gone (D3431), and a plan's removals are judged by what they
// delete (D3430). The lists themselves retire with the delete list (DG1b,
// DG1c).
//
// What it approves and refuses is therefore the class of every other removal,
// in every project, managed or not. Only the TEXT of a refusal turns on the
// project, and the project is read only once the plan is refused
// (managedProject): in a managed project the refusal ends with
// initManagedDeleteAdvice, which names no flag and sends the reader to the
// owner, and outside one it is Guard's own sentence and DeleteHints' lines —
// neither of which names a flag that admits the removal, because none does.
// When whether the project is managed cannot be read, the refusal is neither
// mode's advice: it says the read failed and names no way past it.
//
// The standalone --repo door at a real terminal prints the block above
// (guardRefusalBlock) in place of all of this, and holds every rule stated
// here (the owner's feedback of 2026-11-24, and the brief for it).
//
// A plan that removes a job, or the account a job runs as, while an execution
// is in flight on that job is neither admitted nor refused: it is DEFERRED
// (D3450). Nothing of that root is applied, the one line guard answers with
// says which job the run is executing on, and the next update removes it once
// that run has finished — the same answer whole-root retirement gives the same
// fact (F38). The fact is read here, from the cloud and never from a plan: a
// plan cannot know what is running.
func (r *initRun) guard(ctx context.Context, c *infra.Clients, plan *tf.Plan, own []string) error {
	judged := tf.WithoutRemovals(plan, own)
	facts, err := r.removalFacts(ctx, c, judged)
	if err != nil {
		// The read answers one question — whether a removal is DEFERRED (D3450)
		// — so a plan a project-job delete already refuses is refused without
		// it: the refusal is a definite answer about this plan, and a read that
		// failed is not.
		if refuse := infra.RefuseProjectJobDeletes(plan); refuse != nil {
			return userErr("%v", refuse)
		}
		return err
	}
	// The deferral comes before RefuseProjectJobDeletes: a project job an
	// execution is still running on is DEFERRED, not refused — the same answer
	// the repository root's own job gets (tf.Deferred), because what the
	// refusal is about is a plan this run did not retire, and a run this
	// program may not take off its job is what D3450 leaves for a later update.
	if deferred := tf.Deferred(judged, facts); len(deferred) > 0 {
		// One line, and the root's apply is left for the update that runs once
		// the execution has finished. The job is named rather than the address,
		// because the job is what the reader has to wait for.
		r.rootDeferred = true
		r.rootDeferredLine = "nothing was applied: " + tf.InFlightReason(facts.InFlight[0])
		return errRootDeferred
	}
	if err := infra.RefuseProjectJobDeletes(plan); err != nil {
		return userErr("%v", err)
	}
	if err := tf.Guard(judged, facts); err != nil {
		return r.guardRefusal(ctx, c, judged, facts, err)
	}
	return nil
}

// errRootDeferred is initRun.guard's answer for the plan D3450 defers: this
// root's apply is skipped and left for a later update, and the run goes on to
// the roots that are not held. It is an error rather than a value so that a
// caller which does not handle it fails the run instead of applying a root the
// guard left for later, which is the fail-closed direction.
var errRootDeferred = errors.New("this root's apply is left for a later update")

// guardDeferred reports whether err is that deferral, and hands back the one
// line the step reports as the reason it changed nothing.
func (r *initRun) guardDeferred(err error) (string, bool) {
	if !errors.Is(err, errRootDeferred) {
		return "", false
	}
	return r.rootDeferredLine, true
}

// deferredLine is the one line such a root reports to the step, "" for every
// other root. The engines' own deferral handlers return no line of their own,
// so this is where the step reads it: the retirement paths set the same flag
// for a hold they print as a note themselves, and carry no line here.
func (r *initRun) deferredLine() string {
	if !r.rootDeferred {
		return ""
	}
	return r.rootDeferredLine
}

// removalFacts reads the one fact about a removal no plan carries (D3450):
// whether an execution is running on a job the plan removes, or on an account a
// job the plan removes runs as. It is read once per plan, and only when the
// plan removes a job or an account at all — every other plan is judged by the
// class alone and makes no cloud call.
//
// A job's own service account is read off the plan rather than asked for: a job
// that runs as an account the plan removes carries that account in its own
// view, and a plan that removes an account without the job that runs as it is
// one terraform refuses on its own. The account half is therefore the same read
// as the job half, answered for the account by the job beside it.
//
// Whether the read answers fails closed (a read that could not be made defers
// the root, exactly as a run in flight does): deleting a job kills the run
// executing on it, and that is a person's work.
func (r *initRun) removalFacts(ctx context.Context, c *infra.Clients, plan *tf.Plan) (tf.RemovalFacts, error) {
	jobs := planJobRemovals(plan)
	if len(jobs) == 0 {
		return tf.RemovalFacts{}, nil
	}
	facts := tf.RemovalFacts{}
	for _, j := range jobs {
		busy, answered, warning := infra.JobInFlight(ctx, c, r.gcpProject, r.region, j.name)
		if !answered {
			return tf.RemovalFacts{}, remote(fmt.Errorf("whether an execution is running on job %s could not be read: %s; nothing was applied", safetext.Field(j.name), warning))
		}
		if busy {
			facts.InFlight = append(facts.InFlight, tf.InFlightJob{Name: j.name, Account: j.account})
		}
	}
	return facts, nil
}

// planJob holds the name of a Cloud Run job a plan removes and the service
// account ID it runs as ("" when the plan does not carry one).
type planJob struct {
	name    string
	account string
}

// planJobRemovals is the jobs a plan removes, by the name their own view
// carries: a delete, or a replace in either order, of a
// google_cloud_run_v2_job. A plan that removes the service account a job runs
// as without removing the job names the account and no job, and it is the
// job's own removal that says what that account is (the module writes the job's
// account from the account's ID), so the account is read off the job beside it
// and never guessed from the two names.
func planJobRemovals(p *tf.Plan) []planJob {
	if p == nil {
		return nil
	}
	var out []planJob
	for _, rc := range p.ResourceChanges {
		if rc.Type != "google_cloud_run_v2_job" || !slices.Contains(rc.Change.Actions, "delete") {
			continue
		}
		name := stringAttr(rc.Change.Before, "name")
		if name == "" {
			continue
		}
		out = append(out, planJob{name: name, account: jobAccountOf(rc.Change.Before)})
	}
	return out
}

// jobAccountOf is the service account ID a Cloud Run job's own view says it
// runs as, read out of the nested template terraform reports it in: "" when the
// view carries none, which leaves the account half of D3450 to the job.
func jobAccountOf(view map[string]any) string {
	tmpls, ok := view["template"].([]any)
	if !ok || len(tmpls) == 0 {
		return ""
	}
	outer, ok := tmpls[0].(map[string]any)
	if !ok {
		return ""
	}
	inner, ok := outer["template"].([]any)
	if !ok || len(inner) == 0 {
		return ""
	}
	body, ok := inner[0].(map[string]any)
	if !ok {
		return ""
	}
	email := stringAttr(body, "service_account")
	id, _, found := strings.Cut(email, "@")
	if !found {
		return ""
	}
	return id
}

// stringAttr is a string attribute of a plan's own view, "" when it carries
// none.
func stringAttr(view map[string]any, key string) string {
	s, _ := view[key].(string)
	return s
}

// guardRefusal is the refusal text of a step whose plan the class rule would
// not admit: the managed mode's sentence, the failed read's, or Guard's own
// (guardRefusalBlock) for the standalone --repo door at a real terminal.
func (r *initRun) guardRefusal(ctx context.Context, c *infra.Clients, plan *tf.Plan, facts tf.RemovalFacts, err error) error {
	isManaged, readErr := r.managedProject(ctx, c)
	switch {
	case readErr != nil:
		if r.refusalIsShort() {
			return userErr("%s", r.guardRefusalBlock(plan, facts, managedReadFailedTerminal, false))
		}
		return userErr("%s\nwhether %s is a managed project could not be read (%s), so this refusal names no way past it: say which address is refused to the person who owns the project",
			tf.Guard(plan, facts), safetext.Field(r.projectName), safetext.Field(readErr.Error()))
	case isManaged:
		if r.refusalIsShort() {
			return userErr("%s", r.guardRefusalBlock(plan, facts, managedDeleteAdviceTerminal, false))
		}
		// The managed sentence is written for a refusal about a removal — the
		// one a decision of the owner's is about. A plan this version cannot
		// read or an object moved here from another address is refused without
		// it (Task 3.2's fifth finding): no decision reaches those changes.
		if tf.RefusesAnIrreplaceableRemoval(plan, facts) {
			return userErr("%s. %s", tf.Guard(plan, facts), initManagedDeleteAdvice)
		}
		return userErr("%s", tf.Guard(plan, facts))
	}
	if r.refusalIsShort() {
		return userErr("%s", r.guardRefusalBlock(plan, facts, tf.GuardRefusalAdvice(plan, facts), true))
	}
	// Outside a managed project the refusal keeps the hints that name the flags
	// a run left out of the plan and would keep the resources with (an operator
	// list, the alert's address, the budget's trio) — never a flag that admits
	// the removal, because none does (D3431).
	msg := err.Error()
	for _, h := range infra.DeleteHints(plan, nil) {
		msg += "\nhint: " + h
	}
	return userErr("%s", msg)
}

// initManagedDeleteAdvice is the sentence a managed project's init refusal ends
// with when the plan deletes or replaces something an approval could admit. It
// names no flag and no agent marker (Task 3.2's negative test), and it does not
// point at the owner's delete list either: that list approves deletes in the
// project's agent-authored root only (D72/D74), never in fugaro's own roots,
// so naming it here would send the owner to write an approval that changes
// nothing.
const initManagedDeleteAdvice = "This is a managed project: deleting or replacing fugaro's own resources in it is its owner's decision, made by the owner and not by this session, so say which address is refused to the person who owns the project and stop"

// isManagedFact is managed.IsManaged; a variable only so a test can make the
// read fail in a way the fake APIs do not (an error that is neither a 403/404,
// which the read answers as not managed, nor a 5xx, which the client retries).
var isManagedFact = managed.IsManaged

// managedProject is whether the project this run installs into is managed: the
// creation fact of Task 0.2. Two things turn on it — which text a guard refusal
// ends with, and whether the installation gets the managed deployer's scoped
// roles (managedScope writes the module's managed_deployer_scoped from it) —
// and it is read for both the same way, once.
//
// It fails closed: an error reading the fact is returned, never read as "not
// managed", because not managed is the mode whose refusal ends at Guard's own
// sentence and the hints, and a session that could not read the fact would then
// read a text naming the flags a managed project's owner keeps to themselves.
// a run with no clients to read with is that error too. Only a managed answer
// is kept for the rest of the run (r.managed): a run that created this
// installation's project is managed from the moment its project stage created
// it, before the marker is written at the end of the converge (markCreated) and
// without reading it, and an answer of "not managed" or an error is read again
// by the next refusal rather than remembered.
func (r *initRun) managedProject(ctx context.Context, c *infra.Clients) (bool, error) {
	if r.managed {
		return true, nil
	}
	if c := r.creation(); c != "" && c == r.gcpProject {
		return true, nil
	}
	if c == nil {
		return false, errors.New("no Google client to read the creation fact with")
	}
	ok, _, err := isManagedFact(ctx, c.Storage, c.CRM, r.projectName, r.gcpProject)
	if err != nil {
		return false, err
	}
	if ok {
		r.managed = true
	}
	return ok, nil
}

// carriedBudget is the alert the installation already holds, for a run whose own
// flags and wizard answered no budget: the amount and the currency from the
// project's creation fact — the record a rewrite by `fugaro managed flag` moves,
// so a rewrite reaches the alert on the next update — and the billing account
// from the alert's own resource in the installation root's state, which is the
// one copy of it a machine that never ran the apply can read. Neither comes
// from the local work directory, which a new machine, a cleaned one or a
// console on another host does not have (F19, R7 of
// docs/managed-flag-ergonomics).
//
// A run that answered the budget itself carries nothing: its own figures stand,
// which is D2215's rule — a default never overwrites a recorded amount — seen
// from the other side. An installation whose creation fact records no amount,
// or whose state holds no alert, carries nothing either, and that is the answer
// for every installation that has neither.
//
// The account is read FIRST, and the amount only for an installation that has
// one. The alert's own resource in the state is the one record that says
// whether this installation holds an alert at all, and an installation that
// holds none has nothing to carry — so the creation fact, which is a read of
// the runs bucket and the one both the run's own gate and this carry consult,
// is not read for it. That is most runs: every unmanaged project, and every
// managed one whose alert was never applied.
//
// A read that fails is this run's warning and not its answer: the carry is what
// keeps the alert, and a run that cannot make it plans the alert's deletion,
// which the guard refuses by name with the flags that declare one — the loud
// direction, and the one that never plans a document that forgot the alert on a
// read this program could not make.
func (r *initRun) carriedBudget(ctx context.Context, c *infra.Clients, spec infra.InstallationSpec) (infra.InstallationSpec, error) {
	if spec.Budget != nil {
		return r.explicitBudgetAccount(ctx, c, spec)
	}
	account, found, err := infra.InstallationBudgetAccount(ctx, c, spec.StateBucket)
	if err != nil {
		r.warn(fmt.Sprintf("the billing account of %s's budget alert could not be read from the installation's state, so this run carries no alert: %s", safetext.Field(spec.FugaroProject), safetext.Field(err.Error())))
		return spec, nil
	}
	if !found {
		return spec, nil
	}
	budget, ok, _, err := managed.ReadBudget(ctx, c.Storage, c.CRM, spec.FugaroProject, spec.Project)
	if err != nil {
		r.warn(fmt.Sprintf("the budget %s's creation fact records could not be read while this installation was being planned, so this run carries no alert: %s", safetext.Field(spec.FugaroProject), safetext.Field(err.Error())))
		return spec, nil
	}
	if !ok {
		if !r.o.createProject {
			return spec, nil
		}
		// A resumed first setup: the alert its failed apply made has no
		// creation fact yet, and dropping it would plan its delete.
		amount, currency, found, err := infra.InstallationBudgetFigures(ctx, c, spec.StateBucket)
		if err != nil || !found {
			if err != nil {
				r.warn(fmt.Sprintf("the budget alert's amount could not be read from the installation's state, so this run carries no alert: %s", safetext.Field(err.Error())))
			}
			return spec, nil
		}
		budget = managed.Budget{Amount: amount, Currency: currency}
	}
	spec.CarriedBudget = &infra.Budget{BillingAccount: account, Amount: budget.Amount, CurrencyCode: budget.Currency}
	r.budgetAccount = account
	return spec, nil
}

// explicitBudgetAccount completes a run's own budget: a --budget with no
// --billing-account takes the account the installation's state records for its
// alert (R7), so the owner changes the amount without knowing the account by
// heart. A whole trio reads nothing. Unlike the implicit carry, a failed read
// here stops the run: the figures were asked for and the run cannot declare
// them without the account, so there is no alert to fall back to keeping.
func (r *initRun) explicitBudgetAccount(ctx context.Context, c *infra.Clients, spec infra.InstallationSpec) (infra.InstallationSpec, error) {
	if spec.Budget.BillingAccount != "" {
		r.budgetAccount = spec.Budget.BillingAccount
		return spec, nil
	}
	account, found, err := infra.InstallationBudgetAccount(ctx, c, spec.StateBucket)
	if err != nil {
		return spec, initErr(fmt.Errorf("the installation's state bucket gs://%s could not be read for the billing account of the budget: %s", safetext.Field(spec.StateBucket), safetext.Field(err.Error())))
	}
	if !found {
		return spec, userErr("--budget %d %s names no --billing-account, and the installation's state records no budget alert to take one from: pass --billing-account", spec.Budget.Amount, spec.Budget.CurrencyCode)
	}
	with := *spec.Budget
	with.BillingAccount = account
	spec.Budget = &with
	r.budgetAccount = account
	return spec, nil
}

// managedScope is whether the installation uses managed projects, decided from
// the project's own creation fact: the module's managed_deployer_scoped, which
// is what creates the managed deployer's seven scoped roles and their seven
// conditioned bindings. installRoot is the path that plans the installation
// root with it, and it writes the variable into the tfvars the plan is made
// from. (--forget reads it here too, but only to refuse: it never plans the
// installation root with the answer any more — an installation that holds the
// fence is refused whole by the door, before a plan exists and before the
// workdir is prepared, managedForgetRefusal — and this read, made there and not
// inside the rollback, is what answers for the fence a project's marks no
// longer admit to; the door's other read, of the installation's own tfvars, is
// installationFenceRecorded.)
//
// A failure is the run's own and not a refusal: there is no plan to refuse
// yet, and a run that cannot tell whether the variable belongs on or off plans
// nothing rather than guessing. (The guard's read-error refusal, which is this
// same fact read at the point where a plan exists to refuse, is elsewhere.) The
// text the read failed with is a bounded field: it is a service's words about
// an object in the operator's project, and the operator is who has to act on
// it.
func (r *initRun) managedScope(ctx context.Context, c *infra.Clients) (bool, error) {
	ok, err := r.managedProject(ctx, c)
	if err != nil {
		return false, initErr(fmt.Errorf("whether %s is a managed project could not be read while this installation was being planned: %s", safetext.Field(r.projectName), safetext.Field(err.Error())))
	}
	return ok, nil
}

// prepare writes the root's tfvars, imports and backend configuration.
//
// verifiers is the effective verifier list this run's document must carry
// (effectiveVerifiers), and it is a parameter rather than something read here
// because two of the three callers have no client to read the published node
// with: the rollback passes nil with asFound, so the block is carried exactly as found, and --print-vars passes the config's own answer.
func prepare(wd *infra.Workdir, spec infra.InstallationSpec, im infra.Imports, verifiers []string, asFound bool) (map[string]string, error) {
	now, err := wd.Vars()
	if err != nil {
		return nil, userErr("reading the installation's tfvars: %v", err)
	}
	vars, err := infra.InstallationVars(spec)
	if err != nil {
		return nil, err
	}
	// The keys this spec never carries are carried forward from BOTH documents
	// that can hold them, the older first:
	//
	//   - wd.PrevVars, the snapshot PrepareWorkdir took BEFORE it rebuilt
	//     the tree. It is all an ordinary run has: the tree is fresh, so
	//     no tfvars file is there yet. Never a read of wd.Root at this
	//     point — PrepareWorkdir has already deleted the file it names,
	//     and the read would answer "nothing to carry" for exactly the
	//     installation that opted in.
	//   - wd.Vars, the tfvars the workdir holds NOW. A LATER step of the
	//     same run reaches prepare again — the compute stage's read of the
	//     installation's outputs, on the same workdir — and the keys the
	//     run's own writers put into that document are not in the
	//     snapshot: the credentials service's block, which the
	//     installation stage's own ensureCredentialsService writes before
	//     this root is planned (init_stages.go), is the one that matters.
	//     Without it, the compute stage's first line would rebuild the
	//     document without the block and plan the service away — a plan
	//     the bundle container's prevent_destroy refuses, so the run would
	//     fail after the service had been deployed.
	documents := [][]byte{wd.PrevVars, now}
	// The switch that moves the minter grant is one of them: this spec carries
	// it only in the run that turns it off (LM14's own stage), so every later
	// run of this root would drop the key here, hand the module its default —
	// on — and plan the people's rows back on an installation whose credentials
	// service has already been proved to sign as the runs' signer. The guard
	// reads the same value out of the plan (infra.PeopleMinter), so the rows a
	// dropped key plans are ones nothing refuses either.
	if spec.PeopleMinter == nil {
		for _, prev := range documents {
			if vars, err = infra.CarriedPeopleMinter(vars, prev); err != nil {
				return nil, userErr("reading the installation's tfvars: %v", err)
			}
		}
	}
	if spec.CredentialsService == nil {
		// The credentials service's block is written by the installation
		// stage's own ensureCredentialsService (init_stages.go) and this spec never
		// carries it: the tfvars are rewritten from the spec on every run, so
		// an installation that has the service would lose the key here and plan
		// its removal — a plan the bundle container's prevent_destroy refuses,
		// so every ordinary run of fugaro update after the first would fail
		// instead of applying. The key is carried forward exactly as the
		// workdir had it, present or absent — except its verifier_accounts
		// member, which is the effective list of THIS run (CSR14): the member
		// is new, so an installation that has the block from before this
		// release carries one without it, and one ordinary `fugaro update` has
		// to leave that block naming the verifier account the same apply
		// creates — or `[]`, when the owner cleared the list.
		// asFound is the rollback's: it reads no cloud and has no effective list,
		// and a nil list here would delete the member, so the module's default
		// account would replace the owner's list at the live service in a plan
		// the rollback's own guard lets through.
		for _, prev := range documents {
			if asFound {
				vars, err = infra.CarriedCredentialsServiceAsFound(vars, prev)
			} else {
				vars, err = infra.CarriedCredentialsService(vars, prev, verifiers)
			}
			if err != nil {
				return nil, userErr("reading the installation's tfvars: %v", err)
			}
		}
	}
	// The secrets intake's block is the second key this spec never carries, and
	// it is written by the same run that wrote the service's (init_stages.go's
	// ensureCredentialsService, through carriedIntake and deployCredentialsService):
	// every run of init rewrites the root's tfvars from a spec that does not
	// hold it, so an installation that has the intake would lose the key here
	// and plan the whole service — its account, its two roles, its invoker
	// grants and its revision — away, with the URL it alone records. Carried
	// forward exactly as it was, present or absent, like the service's own
	// block and for the same HARD RULE reason: one missed `fugaro update` is an
	// installation whose dynamic secrets stop being written.
	for _, prev := range documents {
		if vars, err = infra.CarriedIntake(vars, prev); err != nil {
			return nil, userErr("reading the installation's tfvars: %v", err)
		}
	}
	// And the voice hop's, the third key this spec never carries, and the one
	// key of the three the run itself never writes: the block IS the hop's
	// opt-in (var.voice_service, off unless the installation turns it on), so
	// nothing here adds it and a document that has none stays without one. What
	// the carry does is keep an installation that WROTE one, and it is lost here
	// exactly as badly as the two above: the key plans the hop's service, its
	// account, its one role binding and its invoker grants away, and with them
	// the only process that enforces the project's voice policy. Carried forward
	// present or absent, like the intake's.
	for _, prev := range documents {
		if vars, err = infra.CarriedVoiceService(vars, prev); err != nil {
			return nil, userErr("reading the installation's tfvars: %v", err)
		}
	}
	// The mobile service's switch is carried as found, an explicit false
	// included: no run writes it, and keepStateHeldBlocks only fills it in
	// where the previous document recorded nothing.
	for _, prev := range documents {
		if vars, err = infra.CarriedMobileService(vars, prev); err != nil {
			return nil, userErr("reading the installation's tfvars: %v", err)
		}
	}
	// The other key this spec never carries, and for a sharper reason than the
	// opt-in above: it is the deployer's scope, which is what creates the seven
	// scoped roles and their seven conditioned bindings, and a document that
	// loses it plans all fourteen away. installRoot is the path that plans the
	// installation root with it, deciding it from the project's creation fact
	// (through managedScope), and there this carry is a no-op because the spec
	// it was handed already carries the answer; it is the paths that only
	// re-serialize the root — --config-only, the compute stage's read of the
	// installation's outputs, a new machine's config — that would otherwise write a document
	// that reads as an installation without the fence. --forget is not one of
	// those paths: an installation whose document carries the key never reaches
	// this carry, because the run's door refuses `update --forget` for it
	// before the workdir is prepared (installationFenceRecorded,
	// managedForgetRefusal), and a rollback that does reach here has a document
	// with no key in it to carry. So what this carry keeps is the fourteen of
	// every run that rewrites the root's settings and is allowed to run.
	for _, prev := range documents {
		if vars, err = infra.CarriedManagedDeployerScoped(vars, prev); err != nil {
			return nil, userErr("reading the installation's tfvars: %v", err)
		}
	}
	// And the resident orchestrator's block, the fifth key this spec never
	// carries: the account and the bindings of the mobile orchestrator design's
	// section 4.3, which are the whole of what that account may hold (mobile plan
	// task P5.1b). The key is written once, by the writer beside this reader
	// (`fugaro update`'s credentials-service stage,
	// update_orchestrator.go's ensureOrchestratorBlock), and the spec never carries it: what turns the
	// account on is the installation's own record that the block was written,
	// not a value this run's config holds. Without the carry the next `fugaro update` of an
	// installation that opted in hands
	// Terraform a document with no orchestrator block: the plan is the account's
	// and its bindings' removal, and the removal of a google_service_account is
	// data-bearing under D1551, so the run is refused and the installation stops
	// converging — the same shape as the four above, and the same one missed
	// update.
	//
	// Except where the never-list covers the installation: the service refuses
	// to start there, so a carried block fails every apply. Dropping it retires
	// the orchestrator (installRoot forgets the pairing key and admits the rest).
	if orchestratorNeverHere(spec.FugaroProject, spec.Project) == "" {
		for _, prev := range documents {
			if vars, err = infra.CarriedOrchestrator(vars, prev); err != nil {
				return nil, userErr("reading the installation's tfvars: %v", err)
			}
		}
	}
	// And the licence renewal job's block (K4.2), the last of the keys this spec
	// does not always carry. licenceJob writes it only while the coordinator's own
	// readiness holds, and it recomputes that on every run from the history
	// image's tag, the repositories the config records and the App ID it holds
	// (init_firebase.go's coordinatorJob) — so an installation that holds the
	// job and then loses one of the three writes a document without the key, and
	// the container the block names carries prevent_destroy. The carry keeps the
	// installation's record of the job across that rewrite, so the plan is never
	// written from a document that forgot a job the installation still holds;
	// what the module then plans in that state is its own condition's to say
	// (infra.CarriedLicence).
	for _, prev := range documents {
		if vars, err = infra.CarriedLicence(vars, prev); err != nil {
			return nil, userErr("reading the installation's tfvars: %v", err)
		}
	}
	// And the alert the installation already holds, the one carry whose figures
	// are not in a document at all: the amount and the currency come from the
	// project's creation fact and the billing account from the alert's own
	// resource in the root's state, so the carry reaches the installation from
	// any machine (R5, R7 of docs/managed-flag-ergonomics). The run reads them
	// before this call (carriedBudget) and hands them over in the spec; a
	// spec of its own — a run whose flags or wizard answered the budget — is
	// never touched, and neither is a run whose document already names one.
	if spec.CarriedBudget != nil {
		if vars, err = infra.CarriedBudget(vars, spec.CarriedBudget); err != nil {
			return nil, userErr("reading the installation's tfvars: %v", err)
		}
	}
	if err := wd.WriteVars(vars); err != nil {
		return nil, userErr("writing the tfvars: %v", err)
	}
	if err := infra.WriteImports(wd.Root, im); err != nil {
		return nil, userErr("writing the imports: %v", err)
	}
	backend, err := wd.WriteBackend(spec.StateBucket, infra.StatePrefixInstallation)
	if err != nil {
		return nil, userErr("%v", err)
	}
	return backend, nil
}

// rootFingerprints is the store a run reads and writes root fingerprints with.
// A test replaces it for a stored fingerprint whose age the fake bucket cannot
// express: every object it holds was written now, and a fingerprint's age is
// the object's own server time (NU1).
var rootFingerprints = func(c *infra.Clients, bucket string) infra.FingerprintStore {
	return infra.NewFingerprintStore(c.Storage, bucket)
}

// terraformVersion is the terraform on PATH's own version, probed once per run.
// It is one of the inputs a fingerprint covers (NU1): a plan made by another
// binary is not the plan a stored fingerprint stands for.
func (r *initRun) terraformVersion() (string, error) {
	if r.tfVersion != "" {
		return r.tfVersion, nil
	}
	bin := r.tfBin
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("terraform"); err != nil {
			return "", userErr("%s needs terraform (>= 1.9, < 2) on PATH: %v", r.o.doorProgram(), err)
		}
	}
	ver, err := tf.ProbeVersion(bin)
	if err != nil {
		return "", userErr("%v", err)
	}
	r.tfVersion = ver
	return ver, nil
}

// rootFingerprint is the installation root's fingerprint as this run's own
// inputs stand in wd: the tfvars prepare has just written, the embedded tree of
// the root, this release and the terraform on PATH. Two machines holding the
// same of all four compute the same hash, and any one of them moving changes it
// (NU1's ComputeFingerprint).
func (r *initRun) rootFingerprint(wd *infra.Workdir, tfvars []byte) (infra.Fingerprint, error) {
	ver, err := r.terraformVersion()
	if err != nil {
		return infra.Fingerprint{}, err
	}
	dir := "gcp/roots/" + filepath.Base(wd.Root)
	hash, err := infra.ComputeFingerprint(infra.FingerprintInputs{
		Tree: terraform.FS, Dir: dir, Tfvars: tfvars,
		Release: Version, TerraformVersion: ver,
	})
	if err != nil {
		return infra.Fingerprint{}, fmt.Errorf("computing the fingerprint of %s: %w", dir, err)
	}
	return infra.Fingerprint{Root: infra.StatePrefixInstallation, Hash: hash}, nil
}

// rootUnchanged reports whether this run may skip the installation root's plan
// altogether: the stored fingerprint hashes to the same as this run's inputs,
// is under 24 hours old by the object's own server time, and names a state
// generation that has not moved since (NU1's store answers all three).
//
// It renders no plan and runs no init; the outputs the stored fingerprint was
// written with come back with it, which is what the steps after the plan read
// (F29). A read that failed or a store this run has no client for is not a
// match: planning a root that did not need it is cheap, skipping one that did
// is not.
//
// The tfvars digest is kept either way, so the NEXT plan of this same root in
// this same run can say which input moved (rootMovedInput).
func (r *initRun) rootUnchanged(ctx context.Context, c *infra.Clients, bucket string, wd *infra.Workdir) (infra.Fingerprint, bool) {
	vars, err := wd.Vars()
	if err != nil {
		return infra.Fingerprint{}, false
	}
	fp, err := r.rootFingerprint(wd, vars)
	if err != nil {
		return infra.Fingerprint{}, false
	}
	// Read before the record moves: this is what a stage between two plans of
	// this root in one run is asked about (D3477).
	moved := r.rootMovedInput(fp.Root, vars)
	r.noteRootTFVars(fp.Root, vars)
	if stored, ok := r.storedRootFingerprint(ctx, c, bucket, fp); ok {
		return stored, true
	}
	if moved == "" {
		// The bytes are the ones this run already planned, and that plan had
		// nothing to apply: no input moved, so there is nothing for a second
		// plan of this root to find. The first plan's outputs are what the
		// steps after it read, and the root is not planned again — the replan a
		// stage that wrote the same bytes back used to force is the churn this
		// rule exists to stop (D3477). The saved pair is served only for the
		// bytes it was made from: a root planned again since has been dropped
		// (forgetRootConverged), and the digest says so even if one were not.
		if saved, ok := r.rootConverged[fp.Root]; ok && saved.vars == tfVarsDigest(vars) {
			fp.Outputs = saved.outputs
			return fp, true
		}
	}
	if moved != "" {
		// A stage between moved one of the root's inputs, so the plan this run
		// made of it is stale: it is planned once more, and the log names what
		// moved (D3477).
		fmt.Fprintf(r.w, "the installation root's %s moved since this run planned it: planning it once more\n", moved)
	}
	return infra.Fingerprint{}, false
}

// storedRootFingerprint is the store's own decision, on a fingerprint this run
// has already computed: does the record the last converged run wrote for fp's
// root hash to fp's own inputs, is it under 24 hours old by the object's own
// server time, and does it name a state generation that has not moved since
// (NU1's store answers all three)?
//
// It reads and writes no run state — no tfvars digest, no "moved" line — which
// is what lets the images edge's probe ask it (initEngine.installationRootCovered)
// without perturbing the bookkeeping the root's own plan reads (D3477, D3475).
// A read that failed, a store this run has no client for, or a mismatch is not
// a match.
func (r *initRun) storedRootFingerprint(ctx context.Context, c *infra.Clients, bucket string, fp infra.Fingerprint) (infra.Fingerprint, bool) {
	if c == nil || c.Storage == nil {
		return infra.Fingerprint{}, false
	}
	store := rootFingerprints(c, bucket)
	stored, updated, ok, err := store.Read(ctx, fp.Root)
	if err == nil && ok && stored.Hash == fp.Hash && !infra.FingerprintStale(updated, time.Now()) {
		return stored, true
	}
	return infra.Fingerprint{}, false
}

// noteRootTFVars records this run's tfvars digest for root.
func (r *initRun) noteRootTFVars(root string, vars []byte) {
	if r.rootTFVars == nil {
		r.rootTFVars = map[string]string{}
	}
	r.rootTFVars[root] = tfVarsDigest(vars)
}

// tfVarsDigest is the digest this run keys a root's tfvars by: the same bytes
// mean the same inputs, because within one run the embedded tree, the release
// and the terraform binary cannot change.
func tfVarsDigest(vars []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(vars))
}

// convergedRoot is one root's converged plan as this run left it: the outputs
// that plan read, and the digest of the tfvars it was made from. Both halves
// are needed — the outputs to serve, the digest to refuse serving them for
// bytes they were not planned from (rootUnchanged).
type convergedRoot struct {
	vars    string
	outputs []byte
}

// noteRootConverged records the outputs this run's plan of root left, with the
// digest of the tfvars it was made from, for a root that plan found nothing to
// apply for: what a later entry of the same root serves while no input moved
// between them (rootUnchanged). Outputs that cannot be encoded are not
// recorded, which costs a second plan and nothing else.
func (r *initRun) noteRootConverged(root string, vars []byte, raw map[string]json.RawMessage) {
	if raw == nil {
		return
	}
	doc, err := json.Marshal(raw)
	if err != nil {
		return
	}
	if r.rootConverged == nil {
		r.rootConverged = map[string]convergedRoot{}
	}
	r.rootConverged[root] = convergedRoot{vars: tfVarsDigest(vars), outputs: doc}
}

// forgetRootConverged drops what an earlier entry of this run left for root,
// because this root is being planned again: the outputs of a plan that had
// changes to apply are the state before that apply, so a later entry serving
// them would hand the steps after a plan what the installation held before it
// converged.
func (r *initRun) forgetRootConverged(root string) {
	delete(r.rootConverged, root)
}

// rootMovedInput names the input of root that moved since this run last computed
// its fingerprint, or "" when this run has computed none before (an ordinary
// upgrade: the stored fingerprint differs because the release did, and there is
// nothing between two steps of one run to name).
func (r *initRun) rootMovedInput(root string, vars []byte) string {
	prev, ok := r.rootTFVars[root]
	if !ok {
		return ""
	}
	if prev != tfVarsDigest(vars) {
		return infra.VarsFile
	}
	// Equal bytes, equal inputs: within one run the embedded tree, the release
	// and the terraform binary cannot change, so nothing a stage between wrote
	// moved this root's plan. Reading it as a move is the churn this rule is
	// for.
	return ""
}

// settleRootFingerprint writes the installation root's fingerprint once the
// root has really converged: after a clean apply or a plan that found nothing
// to change, and never on a plan-only run, one whose apply was refused,
// declined or stopped, or one that left a change for a later update (D3464,
// D3450, D3456).
//
// Where the run may write the cloud at all is the same rule every other writer
// of this run follows: outside a coding agent's session always, inside one only
// under the managed gate, exactly as writeAdminList does (D1016). A write that
// fails is said and no more: a fingerprint is what makes the next run fast, and
// never a reason for this one to stop converging.
func (r *initRun) settleRootFingerprint(ctx context.Context, c *infra.Clients, bucket string, wd *infra.Workdir, raw map[string]json.RawMessage) {
	if c == nil || c.Storage == nil || r.o.planOnly || r.rootDeferred || r.rootSkipped || !(r.rootApplied || r.rootPlanEmpty) {
		return
	}
	if m := agentMarker(os.Getenv, r.stdinTerminal()); m != "" && !r.gateUnderway() {
		return
	}
	// And not a fingerprint of a run whose lease is somebody else's (UP1b):
	// the record says "this root is converged and the next run may skip it",
	// which is a claim only the update that holds the lease may write. It is
	// checked here as well as before every command, because the apply that
	// just finished is the command the lease was lost under (D3478).
	if err := r.leaseHeld(ctx); err != nil {
		fmt.Fprintf(r.stageDetail(), "the installation's fingerprint was not written: %v\n", err)
		return
	}
	vars, err := wd.Vars()
	if err != nil {
		return
	}
	fp, err := r.rootFingerprint(wd, vars)
	if err != nil {
		fmt.Fprintf(r.stageDetail(), "the installation's fingerprint was not written: %v\n", err)
		return
	}
	doc, err := json.Marshal(raw)
	if err != nil {
		return
	}
	fp.Outputs = doc
	store := rootFingerprints(c, bucket)
	// A record that already says this is left alone: a step with nothing to
	// change writes nothing (D3464), and the object is one the next run reads.
	if stored, _, ok, err := store.Read(ctx, fp.Root); err == nil && ok && stored.Hash == fp.Hash && bytes.Equal(stored.Outputs, doc) {
		return
	}
	if err := store.Write(ctx, fp); err != nil {
		fmt.Fprintf(r.stageDetail(), "the installation's fingerprint was not written: %v\n", err)
	}
}

// install stands up or re-converges the installation: discovery, the state
// bucket, the runs bucket's viewers, then plan, guard, confirm and apply,
// and the local config.
func (r *initRun) install(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, lc *localcfg.Config, spec infra.InstallationSpec, path string, old []byte) (written bool, err error) {
	outs, stop, err := r.installRoot(ctx, c, t, wd, lc, spec)
	if err != nil || stop {
		return false, err
	}
	// 8. The local config.
	if err := r.writeConfig(ctx, lc, spec, outs, path, old, r.res.Applied); err != nil {
		return false, err
	}
	return true, nil
}

// refinedJobs completes the spec's jobs and budget block from the cloud, in
// the order every writer of the installation root's tfvars must use.
func (r *initRun) refinedJobs(ctx context.Context, c *infra.Clients, lc *localcfg.Config, spec infra.InstallationSpec) (infra.InstallationSpec, error) {
	var err error
	if spec, err = r.historyJob(ctx, c, lc, spec); err != nil {
		return spec, err
	}
	spec = r.skipUnbuiltProfileJobs(ctx, c, lc, spec)
	if spec, err = r.coordinatorJob(ctx, c, lc, spec); err != nil {
		return spec, err
	}
	if spec, err = r.licenceJob(lc, spec); err != nil {
		return spec, err
	}
	return r.carriedBudget(ctx, c, spec)
}

// installationPlanInputs is every input the installation root's tfvars and plan
// are made from: the spec refined from the cloud as this run finds it, the
// discovery that comes with it, this run's effective verifier list and the
// project copies D3325 retires. installRoot calls it to plan and apply the root;
// the probe that decides the images edge (initEngine.installationRootCovered,
// D3475) calls it with retire false to ask what tfvars this run's root would be
// planned from, without the destructive retirement the probe must not make and
// the plan a run with copies to retire makes anyway.
//
// The refine is exactly the one main has always done inside installRoot,
// in the same order: what a spec is refined from and when is the plan's own
// account of the installation, not a detail a second caller may reorder.
func (r *initRun) installationPlanInputs(ctx context.Context, c *infra.Clients, lc *localcfg.Config, spec infra.InstallationSpec, retire bool) (infra.InstallationSpec, infra.Imports, []string, []infra.ProjectCopy, error) {
	// The project's schedules, read before anything of this run is planned or
	// applied: see publishedJobsPaused, which is the half of the setting the
	// local layer file cannot answer where this run's layer stage will not keep
	// its bytes — a file that is not there, or one the published object has
	// moved past (D854).
	spec = r.publishedJobsPaused(ctx, lc, spec)
	spec, err := r.refinedJobs(ctx, c, lc, spec)
	if err != nil {
		return spec, infra.Imports{}, nil, nil, err
	}
	// The project copies D3325 retires, marked before discovery reads the
	// project's containers: the mark is what takes a retired copy out of the
	// union that keeps for_each from shrinking (IS13). The probe makes no such
	// mark — it writes the cloud's containers, which a step that only asks
	// whether a root is converged must never do — and it is the run's own
	// retirement that plans the root it is skipped under.
	var retiredCopies []infra.ProjectCopy
	if retire {
		retiredCopies = r.retireProjectCopies(ctx, c, lc, spec)
		// The dead copy the doctor gap warns about (T2.4): a repository the node
		// puts on a shared Bitbucket job reads the project's token, so its own is
		// disabled here rather than left to expire. It shares this step's door,
		// fence and warning shape; it touches nothing the check would keep.
		r.retireSharedJobBitbucketCopies(ctx, lc)
	}
	im, err := infra.DiscoverInstallation(ctx, c, spec)
	if err != nil {
		return spec, infra.Imports{}, nil, nil, initErr(err)
	}
	spec.AdoptLegacyRegistry = im.AdoptLegacyRegistry
	// The installation module's project-wide secret containers: the config's
	// own eligible names unioned with every one discovery found live, so a
	// config edit can never shrink the module's for_each (N3).
	spec.ProjectSecrets = im.ProjectSecrets
	// Where the installation's log bucket already is, when it has one: a
	// bucket's location is permanent, so the plan of an installation whose
	// bucket is `global` must name `global` even though the mapping points
	// elsewhere (R5, F11). Empty means discovery found no bucket, and the
	// spec's own value — place.For's answer — is what the plan creates one in.
	if im.LogBucketLocation != "" {
		spec.LogBucketLocation = im.LogBucketLocation
	}
	// The catalog check's git credentials name a project container only when
	// the plan holds it, which is known only now.
	if spec.OwnGitSecrets, err = infra.LiveGitSecrets(ctx, c, lc); err != nil {
		return spec, infra.Imports{}, nil, nil, initErr(err)
	}
	if spec, err = spec.WithPlannedProjectSecrets(lc); err != nil {
		return spec, infra.Imports{}, nil, nil, err
	}
	// Whether this installation uses managed projects, which is what the
	// module's managed_deployer_scoped turns on: the deployer's seven scoped
	// roles and their seven conditioned bindings (managedDeployerShipped,
	// deploy/terraform/gcp/modules/installation/deployer.tf). The fact is the
	// project's own — the creation fact init's guard refusal reads, and the
	// only record of it that outlives one run — so the run that creates the
	// project and every later run that reaches this function (the setup and
	// update doors, which are the only ones that plan
	// and apply the installation root) write the variable; an installation with
	// no creation fact writes the same tfvars it wrote before the variable
	// existed. A project the owner flags with `fugaro managed flag`
	// gets the fence here, at the next such run, because that command writes
	// the fact and applies nothing. Read here, and not in installOptions,
	// because the answer is a cloud fact: a plain `fugaro update` of a managed
	// installation that dropped the variable would plan the destruction of the
	// fourteen resources the fence is. (--forget used to be the other path that
	// plans this root and read the fact the same way; it plans nothing here any
	// more, and reads the fact only to refuse, at the run's door — see
	// managedScope and managedForgetRefusal.)
	spec.ManagedDeployerScoped, err = r.managedScope(ctx, c)
	if err != nil {
		return spec, infra.Imports{}, nil, nil, err
	}
	verifiers, err := r.effectiveVerifiers(ctx, lc)
	if err != nil {
		return spec, infra.Imports{}, nil, nil, err
	}
	// The roles step's derive, taken again here and never earlier (F29a): the
	// two lists this apply carries are read off the grants node at the last
	// point the run can read one — immediately before the tfvars below, whose
	// plan is the terraform that takes the state lock — so a grant or a revoke
	// that landed since the step ran is what lands, rather than the list that
	// read held. It is nil when the step found no node (no budget backend, a
	// database this installation never adopted), and the lists are then the
	// local config's, as they were before this release.
	if r.accessDerive != nil {
		operators, admins, ok, err := r.accessDerive(ctx)
		if err != nil {
			return spec, infra.Imports{}, nil, nil, err
		}
		if ok {
			spec.Launchers, spec.Operators = operators, admins
		}
	}
	return spec, im, verifiers, retiredCopies, nil
}

// installRoot is the installation root's discovery, plan, guard, confirmation
// and apply, and its outputs. stop means the run ends here (--plan-only).
// fugaro update --firebase-project runs it twice more, as the first and third of its
// applies.
func (r *initRun) installRoot(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, lc *localcfg.Config, spec infra.InstallationSpec) (outs infra.InstallationOutputs, stop bool, err error) {
	// This call's own outcome, cleared before it speaks: every reader of the
	// pair (update_orchestrator.go's orchestratorApplied) asks about THIS call,
	// and a value left over from the stage before it would answer for a plan
	// that stage made.
	r.rootPlanEmpty, r.rootApplied, r.rootSkipped, r.rootDeferred = false, false, false, false
	// Taken here so a call that returns before its apply (an empty plan, a
	// skip, a deferred guard) never leaves it for a later root's apply.
	first := r.beforeFirstApply
	r.beforeFirstApply = nil
	r.rootDeferredLine = ""
	spec, im, verifiers, retiredCopies, err := r.installationPlanInputs(ctx, c, lc, spec, true)
	if err != nil {
		return outs, false, err
	}
	for _, n := range im.Notes {
		r.warn(n)
	}
	backend, err := prepare(wd, spec, im, verifiers, false)
	if err != nil {
		return outs, false, err
	}

	// 3. The state bucket.
	exists, err := infra.CheckStateBucket(ctx, c, spec.Project, spec.StateBucket)
	if err != nil {
		return outs, false, initErr(err)
	}
	if !exists {
		// `update` creates nothing, and a state bucket that is not there is no
		// installation to re-converge: a first installation is `fugaro setup`'s
		// (D5, D12). Without this the re-converge would create the bucket and
		// then the whole installation — the one thing the door exists not to do.
		if r.o.door == updateDoor.name {
			return outs, false, noInstallationRefusal(spec.StateBucket)
		}
		if err := r.confirmOrdinary(fmt.Sprintf("creates gs://%s in %s with versioning, for Terraform state (cents a month)", spec.StateBucket, spec.Region),
			"nothing was created or applied", ""); err != nil {
			return outs, false, err
		}
		if err := infra.CreateStateBucket(ctx, c, spec.Project, spec.Region, spec.StateBucket); err != nil {
			return outs, false, initErr(err)
		}
		fmt.Fprintf(r.w, "created gs://%s; project Viewers can't read it\n", spec.StateBucket)
	} else {
		// A removal that failed after the bucket was created is retried,
		// since the state holds every name, account and condition.
		p, err := infra.BucketPolicy(ctx, c, spec.StateBucket)
		if err != nil {
			return outs, false, initErr(err)
		}
		if grants := infra.ProjectViewerGrants(p); len(grants) > 0 {
			what := fmt.Sprintf("removes project Viewers' read access to gs://%s, which holds the Terraform state (%s)", spec.StateBucket, strings.Join(grants, ", "))
			if r.o.planOnly {
				r.warn("--plan-only changes no IAM; without it, " + r.o.doorProgram() + " " + what)
			} else if r.gateLeavesTheIAMCall() {
				r.warn(r.gateNamesAnIAMCall("gs://" + spec.StateBucket))
			} else {
				if err := r.confirmOrdinary(what, "nothing was applied", ""); err != nil {
					return outs, false, err
				}
				if err := infra.RemoveProjectViewers(ctx, c, spec.StateBucket, p); err != nil {
					return outs, false, initErr(err)
				}
				fmt.Fprintf(r.w, "removed project Viewers' read access to gs://%s\n", spec.StateBucket)
			}
		}
	}

	// The fingerprint is of the document this run applies, and retireProjectJobs
	// takes the legacy axes out of it: out before the fingerprint, or a settled
	// installation never matches the one the last apply stored.
	if err := r.dropLegacyJobAxes(wd); err != nil {
		return outs, false, err
	}

	// 4b. The fingerprint, after the tfvars prepare has just written and before
	// any init or plan: a root whose inputs did not move is not planned at all
	// (D3464). A stored fingerprint under 24 hours old, whose state has not
	// moved since and which hashes to this run's own inputs, means the last
	// converged run planned with exactly these bytes, so this one has nothing
	// to find; the outputs it was written with are what the steps after the
	// plan read (F29), and the run says "unchanged" rather than "No changes"
	// because it truly planned nothing.
	if stored, ok := r.rootUnchanged(ctx, c, spec.StateBucket, wd); ok {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(stored.Outputs, &raw); err != nil {
			return outs, false, remote(fmt.Errorf("reading the cached installation outputs: %w", err))
		}
		if outs, err = infra.DecodeOutputs(raw); err != nil {
			return outs, false, remote(err)
		}
		r.rootPlanEmpty, r.rootSkipped = true, true
		r.res.Changes = &infra.PlanCounts{}
		return outs, false, nil
	}

	// This call is about to plan the root, and a plan is what the outputs the
	// steps after read come from: what an earlier entry of this run left for it
	// was made from other bytes or from a plan this call's apply moves past, so
	// it may not be served again. The tail below records the pair anew when
	// this plan finds nothing to apply.
	r.forgetRootConverged(infra.StatePrefixInstallation)

	// 5. Plan, show, guard, summary.
	if err := t.Init(ctx, backend); err != nil {
		return outs, false, remote(err)
	}
	// The retired copies leave the state before the plan that drops their key:
	// the module's prevent_destroy refuses that plan while the state still
	// holds the instance (U5, IS13).
	r.removeRetiredCopiesFromState(ctx, t, retiredCopies, spec.ProjectSecrets)
	// And the shared project jobs the document no longer declares: their job
	// cannot be deleted by any apply (the module protects it), so the job's
	// address leaves the state, the API delete removes the job itself, and the
	// apply below removes what the instance owned beside it (issue #3686,
	// update_retire_jobs.go).
	jobsRetired, err := r.retireProjectJobs(ctx, c, t, wd, spec)
	if err != nil {
		return outs, false, err
	}
	orchestratorRetiring := orchestratorNeverHere(spec.FugaroProject, spec.Project) != ""
	// What the installation already is: its name may not change, and an
	// unnamed one is named only on request. Before any plan.
	var prior infra.InstallationOutputs
	havePrior := false
	if raw, err := t.Output(ctx); err == nil {
		// Outputs that exist but can't be read must not pass for "no
		// installation": the name check below would be skipped.
		o, err := infra.DecodeOutputs(raw)
		switch {
		case errors.Is(err, infra.ErrNoOutputs):
			// A fresh state: no prior installation yet.
		case err != nil:
			return outs, false, remote(fmt.Errorf("reading the installation's outputs: %w", err))
		default:
			prior, havePrior = o, true
		}
	}
	// The hop's opt-in is the INSTALLATION's and not this machine's, so a
	// document that carries no block is not the same fact as an installation
	// without a hop: keepVoiceHop reads the second out of the outputs just read,
	// before the plan whose document it has to be on disk for.
	if err := r.keepVoiceHop(wd, prior, havePrior); err != nil {
		return outs, false, err
	}
	// Both blocks only exist beside a credentials service, so an installation
	// without one has nothing to keep and the state read is skipped.
	if havePrior && prior.CredentialsService != nil {
		if err := r.keepStateHeldBlocks(ctx, wd, t, lc); err != nil {
			return outs, false, err
		}
	}
	if err := checkInstallationName(r.o.name, lc.Name, prior, havePrior); err != nil {
		return outs, false, err
	}
	// 4. The runs bucket's viewers: an IAM change, so only once the name
	// is known to be the installation's.
	if im.AdoptsRunsBucket() {
		if err := r.runsBucketViewers(ctx, c, spec); err != nil {
			return outs, false, err
		}
	}
	if havePrior && prior.RegistryCleanupDryRun != nil && !*prior.RegistryCleanupDryRun && r.o.registryCleanup == "" {
		// Nothing records a cleanup that was switched on, so say when the
		// default puts it back in dry-run.
		r.warn("registry cleanup is on (or off) in the installation, and this plan puts it back to dry-run: pass --registry-cleanup=on or off to keep it")
	}
	// After keepStateHeldBlocks, whose mobile switch decides the mailbox key.
	if orchestratorRetiring && !r.o.planOnly {
		r.forgetOrchestratorRetired(ctx, t, wd)
	}
	// The cycle the retry runs again (propagationRetry): plan, the managed
	// gate (or the guard and the confirmation), apply. Every pass plans
	// afresh, so a retry after an API Google has not caught up with applies
	// what the new plan holds and never the saved plan of the failed attempt.
	// stop (the caller's own) is a cycle that ended without applying:
	// --plan-only's two ways out.
	cycle := func(ctx context.Context) (*tf.Plan, error) {
		changed, err := t.Plan(ctx, infra.PlanFile)
		if err != nil {
			return nil, remote(err)
		}
		if !changed {
			r.rootPlanEmpty = true
			r.res.Changes = &infra.PlanCounts{}
			fmt.Fprintln(r.stageDetail(), "No changes: the installation matches the plan.")
			if r.o.planOnly {
				stop = true
				return nil, nil
			}
			// A plan with nothing in it is still a run the user confirmed (or one
			// that found the installation already matching): the roles step's writes
			// — the migration's node, and the flags' fold into it — are landed here
			// for the same reason as before an apply, and they are the one change of
			// a run whose apply has nothing to do. A pure rename is exactly this run:
			// the module's variables are unchanged, so the plan is empty, and the
			// node is the record the migration exists to leave.
			return nil, r.landFlaggedLists(ctx)
		}
		plan, err := t.Show(ctx, infra.PlanFile)
		if err != nil {
			return nil, remote(err)
		}
		r.planBlock(plan)
		// The 0.7.0 bucket hardening deletes launchers' old objectAdmin
		// grants; exactly those are allowed, and named (bucket-iam.md H7).
		// A delete is never covered, so the step still asks its own name.
		hardening := infra.HardeningAllowDelete(plan, spec.Launchers, spec.Operators)
		// The upgrade replaces each launcher's grant under an earlier form of
		// the launchers' condition with the current runs/, tokens/ and issues/
		// one (a condition is ForceNew); exactly that replace is allowed, and
		// named (bucket-iam.md H5).
		upgrade := infra.LauncherGrantUpgrade(plan, spec.RunsBucket, spec.Launchers, spec.Operators)
		// The launcher-does-not-mint switch turns off the minter rows this
		// binary's own update removes once the credentials service signs as the
		// runs' signer (LM14, R8); exactly those deletes are allowed, and named
		// (LM20), so the plan the update runs is the one it meant and no more:
		// it is the switch-off plan's own list and no other's:
		// with the switch on, the same delete at the same address is a member
		// dropped from the roster or an orchestrator turned off, and the guard
		// keeps judging it as it always did. The Firebase root is not given this
		// list here: LM14 wires that root's guard at its level (F32).
		identity := infra.IdentityAllowDelete(plan, infra.PeopleMinter(plan))
		// The catalog build identity's per-repository secret accessors leave
		// with IS8 (D3330): the module declares the resource nowhere any more,
		// so the plan of an installation whose state still holds the instances
		// deletes them, and this binary's own removal may not cost the operator
		// a flag (the hard rule above; infra.BuildIdentityAccessorAllowDelete).
		// It is named beside the minter rows because it is the same kind of
		// fact — a removal this binary makes — and reaches the managed gate the
		// same way, so a managed project's record names it rather than warning
		// about an unannounced removal.
		identity = append(identity, infra.BuildIdentityAccessorAllowDelete(plan)...)
		// The catalog's records grants stop being per repository (D3812): the
		// build identity's and the catalog check job's rows were one instance
		// per repository, the record lives at the project's key now, and a
		// resource keyed by a repository is gone from both modules — so the
		// state of an installation at the release behind plans the delete of
		// every instance it holds. Exactly those deletes are named, for the
		// reason above: this binary's own removal may not cost the operator a
		// flag (infra.BuildIdentityRecordsRowsAllowDelete,
		// infra.CatalogCheckRecordsRowsAllowDelete).
		identity = append(identity, infra.BuildIdentityRecordsRowsAllowDelete(plan)...)
		identity = append(identity, infra.CatalogCheckRecordsRowsAllowDelete(plan)...)
		// The resident orchestrator retired from an installation its never-list
		// covers: the account, its grants, the service and the tick go.
		if orchestratorRetiring {
			identity = append(identity, infra.OrchestratorRetireAllowDelete(plan)...)
		}
		// The addresses of the project jobs this run retired on the way in:
		// their instances are out of the state, so the plan's own deletes at
		// them are the service accounts and grants the retired jobs owned, and
		// those are this run's to make — exactly as the minter rows above are
		// (infra.RetireAllowDelete reads the plan, so a plan that does anything
		// else at those addresses is still refused). The gate is handed the
		// same set apart from the two lists above, because what admitted it has
		// to read as the retirement it is.
		retireAllowed := infra.RetireAllowDelete(plan, jobsRetired)
		allowed := append(append(append(slices.Clone(hardening), upgrade...), identity...), retireAllowed...)
		counts := infra.CountPlan(plan)
		// Before the gate, which admits a plan on a managed project and leaves
		// the guard unrun (D1016): a held run's carried block is no deploy only
		// while the plan changes neither service.
		if r.carriedLiveBlock {
			if what := carriedBlockPlanChange(plan); what != "" {
				return plan, userErr("this run deploys nothing and the plan changes %s: run fugaro update at your own terminal", what)
			}
		}
		// The managed gate judges the plan BEFORE the guard and the
		// confirmation, and replaces both when it admits it (D1016,
		// update_managed.go): a session that may not confirm anything reads
		// what the gate refused rather than the guard's advice, which is what
		// a managed project's refusal is about. Everything the guard's own
		// path prints or records stays where it was, on the path that runs it.
		gated, err := r.gateStep(ctx, t, im.Keys(), r.coverOf(r.coverReasons), upgrade, identity, retireAllowed)
		if err != nil {
			return plan, err
		}
		if gated {
			r.res.Changes = &counts
		} else {
			if err := r.guard(ctx, c, plan, allowed); err != nil {
				if _, deferred := r.guardDeferred(err); deferred {
					// D3450: a job this plan removes has a run executing on it,
					// so nothing of this root is applied and the next update
					// makes the removal once that run has finished. The one
					// line is the step's own (engineStage), and the fingerprint
					// is withheld either way (settleRootFingerprint).
					return plan, nil
				}
				return plan, err
			}
			fmt.Fprint(r.screen(), infra.HardeningBanner(hardening))
			fmt.Fprint(r.screen(), infra.LauncherGrantUpgradeBanner(upgrade))
			r.res.Changes = &counts
			if r.o.planOnly {
				fmt.Fprintln(r.w, r.planOnlyLine(filepath.Join(wd.Root, infra.PlanFile)))
				stop = true
				return plan, nil
			}
			// 6. Confirm, 7. apply the plan shown.
			if err := r.confirmPlanned(counts.String()+" applied"+r.installLabel, "nothing was applied", plan, r.notCovered(plan, im.Keys())); err != nil {
				return plan, err
			}
		}
		// The roles step's two writes land here and nowhere earlier — the
		// migration's node and the run's own --operator/--admin folded into it:
		// the run is past the guard and past its confirmation (or past the gate
		// that stands in for it) and is about to apply, so a change that was
		// declined or refused has written nothing, and a write that fails stops
		// the run before GCP holds a grant the node does not (update_access.go's
		// landFlagLists).
		if err := r.landFlaggedLists(ctx); err != nil {
			return plan, err
		}
		// Set BEFORE the apply, so a run that fails inside it is one that
		// reached an apply: what it may have created is state, and the
		// document that names it must stay the one that is planned.
		r.rootApplied = true
		if first != nil {
			f := first
			first = nil
			if err := f(); err != nil {
				return plan, err
			}
		}
		if err := r.applyAndRecord(ctx, t); err != nil {
			return plan, err
		}
		r.res.Applied = true
		if !im.AdoptsRunsBucket() {
			// The apply may just have created the runs bucket, with GCS's
			// project Viewer access; it is ours only if discovery says so.
			after, err := infra.DiscoverInstallation(ctx, c, spec)
			if err != nil {
				return plan, initErr(err)
			}
			if after.AdoptsRunsBucket() {
				if err := r.runsBucketViewers(ctx, c, spec); err != nil {
					return plan, err
				}
			}
		}
		return plan, nil
	}
	if err := propagationRetry(ctx, r.w, "the installation step", cycle); err != nil {
		return outs, false, err
	}
	if stop {
		return outs, true, nil
	}
	raw, err := t.Output(ctx)
	if err != nil {
		return outs, false, remote(err)
	}
	if outs, err = infra.DecodeOutputs(raw); err != nil {
		return outs, false, remote(err)
	}
	r.settleRootFingerprint(ctx, c, spec.StateBucket, wd, raw)
	if r.rootPlanEmpty && !r.rootApplied {
		// A plan with nothing to apply, over the bytes this call prepared: a
		// later entry of this root that is handed the same bytes again has
		// nothing of its own to plan, and serves these outputs (D3477). A
		// tfvars this call cannot read back records nothing, which costs a
		// second plan and nothing else.
		if vars, err := wd.Vars(); err == nil {
			r.noteRootConverged(infra.StatePrefixInstallation, vars, raw)
		}
	}
	return outs, false, nil
}

// keepVoiceHop re-composes the voice hop's block in the installation root's
// tfvars when this run's document records nothing for it and the installation's
// own state says it has a hop.
//
// It exists because the opt-in is recorded in two places and the run reads only
// one of them: prepare carries the block forward from the workdir's own
// document (init.go's CarriedVoiceService), which is THIS machine's copy, while
// the fact that the installation has a hop at all is the installation's — its
// Cloud Run service exists, and the module publishes it as the `voice_service`
// output. A machine that holds no document — a second machine of the
// installation, or one whose state directory was lost — therefore carried
// nothing and planned the hop away: the block is what voice.tf's count reads,
// so a document without one is a plan that removes the service, its account,
// its one role binding and its public invoker binding, and the guard refuses a
// delete of them, so the one documented command stopped converging on an
// installation nobody had asked it to change. That is CLAUDE.md's HARD RULE
// twice over — `fugaro update` is the whole upgrade, and it is the run that
// keeps an installation that opted in (SECURITY.md: "an installation runs one
// only if it asks for it, and `fugaro update` then deploys and keeps it").
//
// prior is the installation's own outputs, read by installRoot immediately
// above the plan this block has to be on disk for, so the read costs nothing
// extra: a hop in them is the module's voice_service output, which exists
// exactly while the variable does. havePrior false is a state with no
// installation yet — a fresh `fugaro setup` — where there is nothing to keep,
// and an installation that never opted in has no such output and gets no block:
// this composes nothing out of the local config, which is what makes the hop
// opt-in rather than default-on like the two services beside it.
//
// A document that records the key as null is the owner turning the hop OFF, and
// it is the one form of "no hop" a run can act on: a missing key is also what a
// machine that never held the document has, which is what the state read above
// is for, while the key written as null is a decision the owner made in the
// installation's own tfvars. So the block is composed only into a document that
// records nothing at all (infra.VoiceServiceRecorded), and the plan that follows
// a null is the hop's removal — its service, its account, its public invoker
// binding and its state read — which is SECURITY.md's "the installation's own
// switch, which takes the service and its grant away". Composing over it would
// put the one PUBLIC endpoint of this tree back on every later update.
//
// The image is the credentials service's recorded reference, which the document
// this run composed carries: the three services are one pin of one image, and
// the run's move of them onto this release's is the credentials-service stage's
// own (moveCredentialsImage), after the policy stage — the hop reads the same
// published node the credentials service does, so its revision moves with the
// service's and never before it. A document with no credentials image (a run
// that deploys no service at all: an agent's session, a development build, or
// an installation whose config cannot carry one) gets no block and is told so,
// because a revision needs an image and this run has none to compose one with.
//
// The service's name is the installation's own, read out of the output that
// says it has a hop at all, and not the constant: the module's variable takes
// any Cloud Run name, and the name is a force-new attribute of
// google_cloud_run_v2_service, so composing the default would plan a replace of
// a service that is named something else — a replace of an irreplaceable
// resource, which tf.Guard refuses and no flag admits (D3431), which
// is the one documented command failing to converge on an installation nobody
// asked it to change, this time on a machine that named its hop service. The
// account's ID is the constant, and it can be: it is not a choice the module's
// variable accepts (variables.tf), which is what keeps the account's one grant
// the one the cover classifies (internal/infra/tf's isVoiceMember).
func (r *initRun) keepVoiceHop(wd *infra.Workdir, prior infra.InstallationOutputs, havePrior bool) error {
	if !havePrior || prior.VoiceService == nil {
		return nil
	}
	doc, err := wd.Vars()
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	recorded, err := infra.VoiceServiceRecorded(doc)
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	if recorded {
		return nil
	}
	image, ok, err := infra.CredentialsServiceImageOf(doc)
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	if !ok {
		r.warn("the installation's own state has a voice hop and this machine's tfvars carry no block for it, and this run has no credentials image to compose one from: the plan below removes the hop — its service, its account, its public invoker binding and its state read — unless var.voice_service is written into the installation's tfvars by hand")
		return nil
	}
	next, err := infra.SetVoiceService(doc, infra.VoiceServiceSpec{
		AccountID: infra.VoiceAccountID,
		Service:   prior.VoiceService.Name,
		Image:     image,
	})
	if err != nil {
		return userErr("setting the voice hop in the installation's %s: %v", infra.VarsFile, err)
	}
	return wd.WriteVars(next)
}

// keepStateHeldBlocks is keepVoiceHop for what only the state still knows after
// a machine loses its tfvars (a new one, or a wiped state directory): the
// resident orchestrator's block, written once and carried from the workdir, and
// the mobile service's switch, which no run writes at all. Without them the plan
// deletes the account, the service, the pairing key and the mailbox key, which
// prevent_destroy then fails as a Terraform stack. The state's resources and not
// the outputs say what the installation holds: the root forwards neither
// module output.
func (r *initRun) keepStateHeldBlocks(ctx context.Context, wd *infra.Workdir, t *tf.TF, lc *localcfg.Config) error {
	st, err := t.ShowState(ctx)
	if err != nil {
		return nil
	}
	holds := func(prefix string) bool {
		return slices.ContainsFunc(st.Addresses(), func(a string) bool { return strings.HasPrefix(a, "module.installation."+prefix+"[") })
	}
	orchestrator, mobile := holds("google_service_account.orchestrator") && orchestratorNeverHere(lc.Name, lc.GCPProject) == "", holds("google_service_account.mobile")
	if !orchestrator && !mobile {
		return nil
	}
	doc, err := wd.Vars()
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	image, ok, err := infra.CredentialsServiceImageOf(doc)
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	if orchestrator {
		held, err := infra.OrchestratorRecorded(doc)
		if err != nil {
			return userErr("reading the installation's %s: %v", infra.VarsFile, err)
		}
		if !held {
			if !ok {
				return userErr("this run composed no credentials service block, so it cannot keep the resident orchestrator; the owner's own fugaro update does")
			}
			spec, err := infra.Orchestrator(lc, image)
			if err != nil {
				return userErr("cannot keep the resident orchestrator: %s", oneLineCLI(err.Error()))
			}
			if doc, err = infra.SetOrchestrator(doc, spec); err != nil {
				return userErr("setting the resident orchestrator in the installation's %s: %v", infra.VarsFile, err)
			}
		}
	}
	if mobile {
		recorded, err := infra.MobileServiceRecorded(doc)
		if err != nil {
			return userErr("reading the installation's %s: %v", infra.VarsFile, err)
		}
		if !recorded {
			if !ok {
				return userErr("the state holds the mobile service and this run composed no credentials service block for it, so the plan would delete it")
			}
			if doc, err = infra.SetMobileServiceOn(doc); err != nil {
				return userErr("setting the mobile service in the installation's %s: %v", infra.VarsFile, err)
			}
		}
	}
	return wd.WriteVars(doc)
}

// runsBucketViewers offers to remove project Viewers' read access to the
// runs bucket, which discovery found ours (in the project, marked). Under
// --plan-only it only says so; declining is allowed and noted.
func (r *initRun) runsBucketViewers(ctx context.Context, c *infra.Clients, spec infra.InstallationSpec) error {
	p, err := infra.BucketPolicy(ctx, c, spec.RunsBucket)
	if err != nil {
		return initErr(err)
	}
	grants := infra.ProjectViewerGrants(p)
	switch {
	case len(grants) == 0:
		return nil
	case r.o.planOnly:
		r.warn(fmt.Sprintf("--plan-only changes no IAM; without it, "+r.o.doorProgram()+" asks to remove project Viewers' read access to gs://%s (%s)", spec.RunsBucket, strings.Join(grants, ", ")))
		return nil
	case r.gateLeavesTheIAMCall():
		// This removal is a Storage IAM call of its own and not a Terraform
		// plan, so it is the one cloud write of these stages the gate has no
		// document to judge: it is left to the owner, whose rerun makes it,
		// rather than made by a session the gate would have had to admit for a
		// write no rule of its own read.
		r.warn(r.gateNamesAnIAMCall("gs://" + spec.RunsBucket))
		return nil
	}
	ok, err := r.askOrdinary(fmt.Sprintf("removes project Viewers' read access to gs://%s, which holds transcripts and caches (%s)", spec.RunsBucket, strings.Join(grants, ", ")), "")
	if err != nil {
		return err
	}
	if !ok {
		r.warn(fmt.Sprintf("project Viewers can still read gs://%s: the removal was not confirmed; rerun "+r.o.doorProgram()+" to remove it", spec.RunsBucket))
		return nil
	}
	if err := infra.RemoveProjectViewers(ctx, c, spec.RunsBucket, p); err != nil {
		return initErr(err)
	}
	fmt.Fprintf(r.w, "removed project Viewers' read access to gs://%s\n", spec.RunsBucket)
	return nil
}

// checkInstallationName refuses a run that would rename the
// installation, or name one that has no name by accident. The name is the
// state's project_name output, the project config's name: and --name; all
// that are set must agree (design §2.5). An installation that has outputs
// but no project_name (applied before M9a) is named only by --name: the
// name is permanent, so it is never taken silently from a config. With no
// outputs yet there is no installation to disagree with.
func checkInstallationName(flagName, configName string, outs infra.InstallationOutputs, haveOutputs bool) error {
	if !haveOutputs {
		return nil
	}
	if outs.ProjectName == "" {
		if flagName == "" {
			return userErr("the installation has no project name yet; naming it is permanent, so pass --name %s to give it the project config's name (see docs/m9-budget-and-dashboard/spec.md §13.1)", configName)
		}
		return nil
	}
	if outs.ProjectName != configName || (flagName != "" && flagName != outs.ProjectName) {
		return userErr("the installation's project name is %s; renaming isn't supported (design §2.5): the project config says %s and --name says %q", outs.ProjectName, configName, flagName)
	}
	return nil
}

// nameFromOutputs completes the project config --config-only starts
// without a name: the file is projects/<project_name>.yaml, the name the
// installation reports. An existing file for that name is the base (its
// repositories are kept) when it belongs to the same GCP project, and
// refused when it doesn't.
func nameFromOutputs(lc *localcfg.Config, outs infra.InstallationOutputs) (*localcfg.Config, string, []byte, error) {
	name := outs.ProjectName
	if name == "" {
		return nil, "", nil, userErr("the installation has no project name yet; an operator runs fugaro setup --name <name> first (see docs/m9-budget-and-dashboard/spec.md §13.1)")
	}
	path, err := localcfg.ProjectPath(os.Getenv, name)
	if err != nil {
		return nil, "", nil, userErr("the installation's project name: %v", err)
	}
	existing, _, err := localcfg.LoadProject(os.Getenv, name)
	switch {
	case errors.Is(err, localcfg.ErrMissing):
		next := *lc
		next.Name = name
		return &next, path, nil, nil
	case err != nil:
		return nil, "", nil, userErr("%v", err)
	case existing.GCPProject != lc.GCPProject:
		return nil, "", nil, userErr("%s is project %s's config, for GCP project %s, but --gcp-project says %s; the installation's project name is %s", path, name, existing.GCPProject, lc.GCPProject, name)
	}
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return nil, "", nil, userErr("reading the project config: %v", err)
	}
	return existing, path, old, nil
}

// effectiveVerifiers is the verifier list this run's installation tfvars must
// carry (CSR14): the owner's own when the local config states one — an
// explicit empty list included, which is their clear — the published node's
// when it does not, and nil when neither names a verifier. nil is not "no
// verifiers": it is the state the module's own default is for, the address of
// the verifier account the same apply creates (verifier.tf).
//
// The node read is TOLERANT of exactly two states, and that is deliberate:
// this runs on every ordinary `fugaro update`, including the one that upgrades
// an installation whose node predates the key, so it is the read that answers
// for the credentials service's block too (init_stages.go's
// deployCredentialsService writes the block, and this member is what that
// block ends up carrying). The two states tolerated are the two in which the
// node says nothing about a verifier and the config's own
// list is the whole answer: nothing is published (a config naming no budget
// backend, which is no error at all), and a node OLDER than this binary, which
// the same run's policy stage migrates in place (olderPolicyNode). Stopping on
// the second would be the operator step CLAUDE.md's HARD RULE forbids;
// answering with the config's own list is what lets that one run write the
// account's address and migrate the node itself.
//
// Every OTHER failure is returned, and that is the same HARD RULE read the
// other way round. A node a NEWER binary published, a node whose top-level
// keys this Fugaro does not know, a node that cannot be parsed, one the
// deployed rules refuse, an outage — none of them says the installation names
// no verifier, and a read that failed must not be answered as if it had said
// so. The answer here is not a readonly one: prepare writes the member's
// value into the installation's tfvars (deleting the owner's list) and
// writeConfig writes the same address into the local config, which the run's
// policy stage then publishes over the node — so an error swallowed here
// replaces the owner's published list, permanently, with the installation's
// own account, and does it in the run that reports success.
func (r *initRun) effectiveVerifiers(ctx context.Context, lc *localcfg.Config) ([]string, error) {
	p, _, err := r.policyMemo().read(ctx, lc)
	if err != nil {
		if !olderPolicyNode(err) {
			return nil, fmt.Errorf("the verifier accounts this installation's document must carry could not be read: %w", policyReadErr(err))
		}
		p = nil
	}
	if p == nil {
		return lc.VerifierAccountsEffective(nil), nil
	}
	return lc.VerifierAccountsEffective(p.VerifierAccounts), nil
}

// configOnly writes the local config alone, from the installation's
// outputs when its state is reachable, else from the flags. The outputs
// name the project: a config without a name takes theirs, and one with a
// name must match it.
func (r *initRun) configOnly(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, lc *localcfg.Config, spec infra.InstallationSpec, path string, old []byte) error {
	outs, err := r.readOutputsOnly(ctx, c, t, wd, spec)
	switch {
	case errors.Is(err, errNoState), errors.Is(err, infra.ErrNoOutputs):
		if lc.Name == "" {
			return userErr("there is no project config and no installation state to take the project's name from (%v): pass --name", err)
		}
		// Nothing applied yet: only then do the flags stand in.
		host, herr := infra.RegistryHost(lc)
		if herr != nil {
			return initErr(herr)
		}
		r.warn(fmt.Sprintf("the installation has no state yet (%v); the local config is written from the flags", err))
		outs = infra.InstallationOutputs{RunsBucket: spec.RunsBucket, RegistryHost: host, LogView: lc.LogView}
	case err != nil:
		// A state bucket that isn't ours, or a state that can't be read, is
		// a failure, not something to work around.
		return initErr(err)
	case lc.Name == "":
		if lc, path, old, err = nameFromOutputs(lc, outs); err != nil {
			return err
		}
		r.setProject(lc)
		printProjectHeader(r.cmd.ErrOrStderr(), lc)
	case outs.ProjectName == "":
		return userErr("the installation has no project name yet; an operator runs fugaro setup --name %s first (see docs/m9-budget-and-dashboard/spec.md §13.1)", lc.Name)
	case outs.ProjectName != lc.Name:
		return userErr("the installation's project name is %s; renaming isn't supported (design §2.5): project config %s names it %s", outs.ProjectName, path, lc.Name)
	}
	return r.writeConfig(ctx, lc, spec, outs, path, old, false)
}

// errNoState is a state bucket that doesn't exist yet.
var errNoState = errors.New("no state bucket")

// noInstallationRefusal is the one refusal of a run that looked for an
// installation and found none: the sentence names the state bucket it looked
// for and the door that makes one. It is one function because it is one fact in
// two places — `update`'s converge, which would otherwise create the bucket and
// then the whole installation (installRoot), and the `--repo` engine, which
// reaches the same state bucket from a checkout — and both name `fugaro setup`,
// the door a first installation is (D5, D12).
func noInstallationRefusal(stateBucket string) error {
	return userErr("there is no Terraform state bucket gs://%s, so no installation: run fugaro setup first", stateBucket)
}

func (r *initRun) readOutputs(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, lc *localcfg.Config, spec infra.InstallationSpec) (infra.InstallationOutputs, error) {
	if err := r.requireState(ctx, c, spec); err != nil {
		return infra.InstallationOutputs{}, err
	}
	verifiers, err := r.effectiveVerifiers(ctx, lc)
	if err != nil {
		return infra.InstallationOutputs{}, err
	}
	// This prepare rewrites the installation root's tfvars from its spec, so the
	// spec is refined as installRoot's is: a document this read leaves with an
	// unrefined job (the history job's deploy_job false, a licence block with no
	// coordinator job) or without the budget key is that job's or the alert's
	// change in the next apply of this root.
	spec, err = r.refinedJobs(ctx, c, lc, spec)
	if err != nil {
		return infra.InstallationOutputs{}, err
	}
	if _, err := prepare(wd, spec, infra.Imports{}, verifiers, false); err != nil {
		return infra.InstallationOutputs{}, err
	}
	return r.stateOutputs(ctx, t, wd, spec)
}

// readOutputsOnly is for the modes that write no root: it writes the backend
// config and nothing else, so no tfvars, no registry read and no history warning
// (D4690).
func (r *initRun) readOutputsOnly(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, spec infra.InstallationSpec) (infra.InstallationOutputs, error) {
	// PrepareWorkdir deleted the installation's tfvars; put back the file the
	// run started with, unchanged and before any refusal, so the fence and carried keys survive.
	if wd.PrevVars != nil {
		if err := wd.WriteVars(wd.PrevVars); err != nil {
			return infra.InstallationOutputs{}, userErr("restoring the tfvars: %v", err)
		}
	}
	if err := r.requireState(ctx, c, spec); err != nil {
		return infra.InstallationOutputs{}, err
	}
	return r.stateOutputs(ctx, t, wd, spec)
}

func (r *initRun) requireState(ctx context.Context, c *infra.Clients, spec infra.InstallationSpec) error {
	exists, err := infra.CheckStateBucket(ctx, c, spec.Project, spec.StateBucket)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w gs://%s", errNoState, spec.StateBucket)
	}
	return nil
}

// stateOutputs writes the backend config and reads the outputs: the part both readers share.
func (r *initRun) stateOutputs(ctx context.Context, t *tf.TF, wd *infra.Workdir, spec infra.InstallationSpec) (infra.InstallationOutputs, error) {
	backend, err := wd.WriteBackend(spec.StateBucket, infra.StatePrefixInstallation)
	if err != nil {
		return infra.InstallationOutputs{}, userErr("%v", err)
	}
	if err := t.Init(ctx, backend); err != nil {
		return infra.InstallationOutputs{}, remote(err)
	}
	raw, err := t.Output(ctx)
	if err != nil {
		return infra.InstallationOutputs{}, remote(err)
	}
	return infra.DecodeOutputs(raw)
}

// carryBakeAnswer writes the answer this run was given about baking into the
// local config it is about to write (IS7, D1901) — the wizard's question, or
// --bake-repos — and returns whether there was an answer to carry.
//
// Two writers call it, and they have to agree. One is writeConfig, for a run
// that reaches its installation. The other is init_project.go's pauseBecause,
// which writes the local config of the first run that pauses for billing — and
// that run never reaches writeConfig, because the Project stage is before
// Installation (init_stages.go). An answer carried only by writeConfig would be
// lost for good on that path: the rerun reads a config, so the wizard asks it
// nothing, and an absent key means yes — a person who answered no would get
// baking on, with no question ever again.
//
// It is written because only a written value can carry a no: the value is what
// the same run's policy stage publishes (init_policy_publish.go reads the file
// through lc, which writeConfig moves to next at its end).
func (r *initRun) carryBakeAnswer(next *localcfg.Config) bool {
	if !r.o.bakeReposChanged {
		return false
	}
	answer := r.o.bakeRepos
	next.BakeRepos = &answer
	return true
}

// carryRigorAnswer writes the wizard's rigor answer into the local config the
// run is about to write (task W of docs/rigor-command/implementation-plan.md;
// D900) — the question's answer, or --rigor.
//
// It is written because the answer is a person's, given once, and the two
// writes are stages apart: this file is written by the Installation stage, and
// the Layer stage that writes the mode into the project layer comes after the
// Repository stage. A run that fails or stops in between would otherwise lose
// the answer for good — the config it left means the next converge is not a
// first run, so the wizard asks nothing and --rigor is refused by name
// (setupRigorRefusal), and the project runs the built-in pro until the person
// finds `fugaro rigor set`. The Layer stage reads the key and clears it once
// the layer file carries the mode (init_layer_stage.go), so what a later run
// writes is the owner's `fugaro rigor set` and never this answer again.
func (r *initRun) carryRigorAnswer(next *localcfg.Config) {
	if r.o.rigor == "" {
		return
	}
	next.RigorPending = r.o.rigor
}

// writeConfig writes the local config from the installation's outputs and
// the flags, keeping everything else (repos, the legacy registry, the
// endpoints) and dropping build.service_account. It shows the diff first,
// and backs up the file it replaces. A diff is confirmed by the apply's
// confirmation (confirmed), else it asks on its own.
func (r *initRun) writeConfig(ctx context.Context, lc *localcfg.Config, spec infra.InstallationSpec, outs infra.InstallationOutputs, path string, old []byte, confirmed bool) error {
	if outs.ProjectName != "" && outs.ProjectName != lc.Name {
		return userErr("the installation's project name is %s, but the project config names %s; it isn't rewritten (renaming isn't supported, design §2.5)", outs.ProjectName, lc.Name)
	}
	r.res.Outputs = &outs
	r.projects.retry()
	// An earlier step of this run (the catalog guard, the default profile) may
	// have rewritten the file since it was read: build on its bytes, or the
	// write would drop that edit and the stale-write check would refuse it.
	if old != nil {
		if cur, moved, err := configMoved(path, old); err == nil && moved {
			if fresh, err := localcfg.ParseJoined(cur); err == nil && fresh.GCPProject == lc.GCPProject {
				if r.agentPub != nil {
					fresh = r.agentViewOf(fresh)
				}
				if fresh.ImageSource == "" {
					fresh.ImageSource = lc.ImageSource // the run's fill (setup) is not in the file yet
				}
				*lc, old = *fresh, cur
			}
		}
	}
	next := *lc
	carried := r.carryBakeAnswer(&next)
	r.carryRigorAnswer(&next)
	if outs.RunsBucket != "" {
		next.RunsBucket = outs.RunsBucket
	}
	next.RegistryHost = outs.RegistryHost
	next.SetupPending = ""
	next.BudgetPending = nil
	next.LogView = outs.LogView
	next.Terraform.StateBucket = spec.StateBucket
	if r.o.operatorsChanged {
		next.Terraform.Operators = slices.Clone(spec.Launchers)
	}
	if r.o.adminsChanged {
		next.Terraform.Admins = slices.Clone(spec.Operators)
	}
	if r.o.alertEmailChanged {
		next.Terraform.AlertEmail = r.o.alertEmail
	}
	if r.o.baseImageChanged {
		next.BaseImages = maps.Clone(next.BaseImages)
		if next.BaseImages == nil {
			next.BaseImages = map[string]string{}
		}
		for _, v := range r.o.baseImages {
			kind, ref, err := localcfg.ParseBaseImageFlag(v)
			if err != nil {
				return userErr("%v", err)
			}
			next.BaseImages[kind] = ref
			if n := localcfg.BaseImageNameKind(ref); n != kind {
				r.warn(fmt.Sprintf("--base-image %s names an image whose repository is not fugaro-%s: make sure it is the %s base image", v, kind, kind))
			}
		}
	}
	next.Build.ServiceAccount = ""
	// The credentials service, from the installation's own record: the
	// module's output carries the service's URL once the run has filled the
	// audience (init_stages.go's fillCredentialsAudience), and this is what
	// puts it in the local config — and so in the published one — for `fugaro
	// run` to hand to a job. An installation whose outputs carry no service
	// (an installation whose deploy could not happen, or one whose block the
	// owner deleted) clears the block: the URL it named is not a service that
	// exists any more, and a launch that carried it would put a dead address
	// on a job.
	//
	// It is set from the OUTPUTS and not from a flag: there is no way for a
	// person to write this value by hand, because there is no way for them to
	// know it (Cloud Run's URL carries the project number).
	next.CredentialsService = credentialsServiceBlock(outs.CredentialsService)
	r.readFromCloud("credentials_service", "intake")
	// And the block's one local fact, which no output carries (T13 of
	// docs/credentials-identity-repo): the time this machine first deployed a
	// service that signs the repository claim. The outputs name the service's
	// address and nothing about when it began signing, so a block rebuilt from
	// them alone would date the deploy again on every update — and the release
	// that drops the repository table reads this as the claim's age, where a
	// value that moves is the one thing it may not do (R1).
	if next.CredentialsService != nil && lc.CredentialsService != nil {
		next.CredentialsService.RepoClaimDeployedAt = lc.CredentialsService.RepoClaimDeployedAt
	}
	// The intake's own address, from the installation's own record too
	// (docs/intake-standalone, D3770): the module's `intake` output carries the
	// URL Cloud Run assigned the service, and this record is where `fugaro
	// secrets` reads it. It is set from the OUTPUTS and not from a flag for the
	// service's own reason above — only the deployment knows the address. It is
	// published with the project document (D4484), and each machine's converge
	// writes its own value here from the outputs (R5). An installation whose outputs carry no
	// intake clears the key: an address left for an intake that is gone is one
	// a person's token would be sent to for nothing.
	next.Intake = intakeBlock(outs.Intake)
	// The coordinator's opt-in, from the installation's own record as well:
	// an account in the outputs is an installation whose owner opted in, and
	// a config that did not say so would plan its removal on the next run.
	// It is never cleared here; turning the coordinator off is the owner's
	// edit of this key, and the next run's plan shows the removal.
	if outs.CoordinatorServiceAccount != "" {
		next.Terraform.Coordinator = true
	}
	// The verifier account (CSR14): the address of the account the
	// installation's own module creates, written here — and not read from an
	// output — so that the SAME run's policy stage publishes a node that names
	// it and the installation root hands the service a list that admits it. The
	// address is a fact of the configuration, because the module's account ID
	// is a literal (infra.VerifierAccountID): that is what lets one ordinary
	// `fugaro update` create the account, name it for the service and publish
	// it, with no output to read back and no second run nobody was told to
	// make (CLAUDE.md's HARD RULE).
	//
	// It is written ONLY when nothing anywhere names a verifier — the local
	// config is silent and the published node names none — which is the state
	// the module's default is for. A config that states a list keeps it, the
	// owner's `[]` included (the keep rule, localcfg.VerifierAccountsEffective):
	// otherwise an update from a machine whose config merely predates the key
	// would replace the list another machine set, and an owner's clear would be
	// undone by the next run.
	//
	// It is written on EVERY installation, and that is deliberate. The state
	// this write must serve is the run that deploys the credentials service,
	// and that run cannot be told apart from the others here: the installation
	// stage writes this config before its own apply has created the account, so
	// a gate on the service (its block, its outputs) would leave the run's own
	// apply creating the account while the node still named nobody — the second
	// run nobody was told to make (CLAUDE.md's HARD RULE). What the
	// unconditional write costs is a name on an installation whose block the
	// owner deleted: no service reads it and no caller can be admitted by it
	// while the service does not exist, and the block's return turns it into
	// the account it named all along.
	verifiers, err := r.effectiveVerifiers(ctx, lc)
	if err != nil {
		return err
	}
	if verifiers == nil {
		next.VerifierAccounts = &[]string{infra.VerifierAccountID + "@" + lc.GCPProject + ".iam.gserviceaccount.com"}
		r.verifierDerived = true
	}
	if r.mutate != nil {
		r.mutate(&next)
	}
	switch {
	case r.o.schedulerRegion != "":
		next.SchedulerRegion = r.o.schedulerRegion
	case next.SchedulerRegion == "":
		sr, err := gcp.SchedulerRegion(next.Region)
		if err != nil {
			return userErr("%v", err)
		}
		next.SchedulerRegion = sr
	}
	if err := r.writeLocalConfig(&next, path, old, confirmed); err != nil {
		return err
	}
	if carried {
		// The switch answers what the next build does, not what the images
		// that exist did: the reader of the answer is owed that
		// (noteBakeRebuild, setup.go).
		r.noteBakeRebuild()
	}
	// The engine's own view of the local config follows the file it just
	// wrote, the way init_images.go's does after the pin: the stages that run
	// after this one — the policy stage, the layer stage — read this struct,
	// and a value written here that they could not
	// see would be one the same run contradicted. It is what makes the
	// verifier account above reach the published node in the run that writes
	// it (effectiveVerifiers reads this struct through the policy stage's
	// own read of it).
	*lc = next
	// The file just replaced is half of what the policy stage's plan is made of,
	// and the plan the stage holds was made in the read-only preview pass, before
	// any of this: the members this write has just moved are not in it. The
	// verifier account's address (CSR14) is the one that made the difference
	// visible — it is written here for the first time on an installation whose
	// config predates the key — and the node a stale plan publishes is one the
	// stage's own Verify refuses ("the published policy was written but still
	// does not carry what the local config states"), which is the second run
	// nobody was told to make. The rules stage drops the same read after its own
	// deploy, for the same reason (init_rules_stage.go): the stage re-plans at
	// its own check, which the loop makes right before it applies.
	if r.policyStage != nil {
		r.policyStage.forget()
	}
	// The workspace stage's plan is made of the same file, and the same write
	// gives it the database the config did not name a moment ago: its own
	// comment says the rest (update_workspace.go).
	if r.workspaceStage != nil {
		r.workspaceStage.forget()
	}
	if !r.o.planOnly {
		r.publishSharedConfig(ctx, &next)
	}
	return nil
}

// credentialsServiceBlock is the local config's credentials_service block for
// an installation whose outputs carry s: nil when they carry none.
//
// The URL is the one field, and the block is nil rather than empty when the
// installation has no service, because the block's PRESENCE is what `fugaro
// run` reads as "this installation has one" — an empty block would put an
// empty variable on a job, which the runner reads as set (the runner's own
// check is `url == ""`, so an empty value is "no service" there, but the
// provider gate in internal/gitprov reads presence) and which the config
// loader refuses in the first place.
func credentialsServiceBlock(s *infra.CredentialsService) *localcfg.CredentialsService {
	if s == nil || s.URL == "" {
		return nil
	}
	return &localcfg.CredentialsService{URL: s.URL}
}

// intakeBlock is the local config's intake block for an installation whose
// outputs carry s: nil when they carry none, the way credentialsServiceBlock
// is for the service beside it (docs/intake-standalone, D3770).
//
// The URL is the one field, and the block is nil rather than empty when the
// installation has no intake, because the loader refuses a block with no url
// rather than reading it as "no intake" (R8): the block's presence is what
// says an installation has one, and a caller would otherwise mint a token for
// an audience that is no address. The value is not held to R8's shape here:
// the write below parses the config before it writes it, which is the one rule
// for both this block and the service's, and that refusal is what keeps one
// bad output from leaving a file every later command would refuse.
func intakeBlock(s *infra.IntakeService) *localcfg.IntakeService {
	if s == nil || s.URL == "" {
		return nil
	}
	return &localcfg.IntakeService{URL: s.URL}
}

// publishSharedConfig publishes the shared config after the local config is
// written. A failure only warns: the installation works without it. During
// `fugaro update` it only notes that one is owed: flushShared publishes once.
func (r *initRun) publishSharedConfig(ctx context.Context, lc *localcfg.Config) {
	if r.deferShared {
		r.sharedOwed, r.sharedAsked = true, true
		return
	}
	r.publishSharedNow(ctx, lc)
}

// flushShared is the one publish of an update, of the local config as the file
// holds it: never the engine's in-memory copy, which can carry views no stage
// wrote. It runs for a failed or cancelled update too.
func (r *initRun) flushShared(ctx context.Context) {
	if !r.sharedOwed {
		return
	}
	r.sharedOwed, r.deferShared = false, false
	// A run answered "no" publishes only what a step it did take asked for.
	if !r.sharedAsked && r.cmd != nil && r.cmd.Annotations[answeredNo] != "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if lost := r.leaseHeld(ctx); lost != nil {
		r.sharedOutcome = "not published: another update took over"
		return
	}
	path := cmp.Or(r.res.Config, r.sharedPath)
	if path == "" {
		return
	}
	lc, err := localcfg.Load(path)
	switch {
	case errors.Is(err, localcfg.ErrMissing):
	case err != nil:
		r.warn("could not publish the shared config: " + err.Error())
		r.sharedOutcome = "not published: " + report.Short(oneLineCLI(err.Error()))
	default:
		r.res.Config = path
		r.sharedOutcome = r.publishSharedNow(ctx, lc)
	}
}

// publishSharedNow publishes lc and says how it ended: published, unchanged or
// not published with why.
func (r *initRun) publishSharedNow(ctx context.Context, lc *localcfg.Config) string {
	if m := agentMarker(os.Getenv, r.stdinTerminal()); m != "" {
		fmt.Fprintf(r.w, "note: the shared config was not published: %s; run "+r.o.doorProgram()+" --publish-config in your own terminal\n", initflow.AgentRefusal(m))
		return "not published: a coding agent's session"
	}
	unchanged, why := false, "skipped"
	ctx = context.WithValue(withConfigPin(ctx, r.pin), sharedUnchangedKey{}, &unchanged)
	written, publishedOptIn, err := publishSharedWarn(ctx, lc, func(m string) { why = m; r.warn(m) })
	if err != nil {
		r.warn("could not publish the shared config: " + err.Error() + " (teammates will need fugaro setup until it is published)")
		return "not published: " + report.Short(oneLineCLI(err.Error()))
	}
	if r.lc != nil && lc != r.lc && lc.ProjectConfigGeneration != "" {
		r.lc.ProjectConfigGeneration = lc.ProjectConfigGeneration
	}
	if written {
		if !unchanged {
			fmt.Fprintf(r.stageDetail(), "published the shared config to %s/%s\n", lc.BucketURL(), infra.SharedConfigObject)
		}
		// r.res.Config is the file writeLocalConfig wrote immediately before this
		// publish, which is the file whose copy of the fact follows it (R15).
		r.refreshLocalOptIn(r.res.Config, publishedOptIn)
	}
	switch {
	case !written:
		return "not published: " + report.Short(strings.TrimPrefix(why, "not publishing the shared config: "))
	case unchanged:
		return "unchanged"
	}
	return "published"
}

// refreshLocalOptIn rewrites this machine's own copy of the batch block's opt-in
// fact from the one a publish has just left in the runs bucket (R15). The
// published object is the installation's copy of the fact and this file's is one
// machine's, so after a publish the two hold the same value: a file that says
// `in` while the installation withdrew — or the reverse — follows the published
// copy here, which is how the window O19 describes closes on this machine
// without its person doing anything. The field is written as the value the
// published block carries, "" included: an absent fact is a state of its own and
// not a withdrawal (C1, D3111), and a machine's copy of the fact is never the
// authority (R15), so a stray local value is dropped the same way a stale one is
// replaced. What is written is the file's ordinary write — the diff, the backup,
// no question: the publish this belongs to is what the person asked for — and a
// file already holding the value is not written at all.
//
// A machine with no batch block of its own is left alone: it has stated no fact,
// and writing one into its file would be the publish inventing an opt-in nobody
// wrote (BR18 owns the block a selection writes). A file that cannot be read or
// parsed is left alone too: the publish itself has succeeded, and this is the
// file's copy following it, never a reason to fail the command that asked for it.
func (r *initRun) refreshLocalOptIn(path, publishedOptIn string) {
	if path == "" {
		return
	}
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return
	}
	cur, err := localcfg.ParseJoined(old)
	if err != nil || cur.Batch == nil || cur.Batch.OptIn == publishedOptIn {
		return
	}
	next := *cur
	block := *cur.Batch
	block.OptIn = publishedOptIn
	next.Batch = &block
	if err := r.writeLocalConfig(&next, path, old, true); err != nil {
		r.warn("the local config's batch opt-in was not refreshed: " + err.Error())
	}
}

// updateResolved is the door's resolved-issues step (update_resolved.go,
// T-RU5), and it is the last thing an update that converged does with the
// installation: it records which two releases this update spans and prints
// what this release fixes about the project's filed issues.
//
// It sits here, beside publishSharedConfig and after the loop rather than at
// the door, because of the one thing it owes that the offer beside it does
// not: the --json document. --json prints initResult the moment the converge
// ends (printResult, from the loop's own outcome), so a step that added a
// field to it after the run had returned would add it to a document already on
// stdout. Everything else about it is built to be missed rather than felt (the
// hard rule): the run reaches here only with every stage applied and nothing
// left for the person, every failure inside it is a line not printed, and the
// pass it runs is bounded to twenty seconds.
func (r *initRun) updateResolved(ctx context.Context) {
	if !updateResolvedRuns(r.o) || len(r.res.LeftForYou) > 0 {
		return
	}
	// The bucket the run converged against, opened through the retry offer's
	// own seam: the question is the same one — which project did this run
	// converge, and where is its store — and a second seam would be a second
	// answer to it.
	b, err := updateRetryBucket(ctx, r.o.cloud, updateRetryProject(r.o, nil))
	if err != nil {
		return
	}
	defer func() { _ = b.Close() }()
	r.res.ResolvedIssues = r.printResolvedIssues(ctx, b)
}

// keepNewerGeneration stops a write built from a copy pinned before a publish
// from putting the older project_config_generation back over the file's (D4453).
// A copy with no readable generation takes the file's.
func keepNewerGeneration(next *localcfg.Config, old []byte) {
	if old == nil {
		return
	}
	cur, err := localcfg.ParseJoined(old)
	if err != nil {
		return
	}
	have, err1 := strconv.ParseInt(cur.ProjectConfigGeneration, 10, 64)
	mine, err2 := strconv.ParseInt(next.ProjectConfigGeneration, 10, 64)
	if err1 == nil && (err2 != nil || have > mine) {
		next.ProjectConfigGeneration = cur.ProjectConfigGeneration
	}
}

// writeLocalConfig writes next to path, showing the diff first and backing
// up the file it replaces. A diff is confirmed by an apply's confirmation
// (confirmed), else it asks on its own. An unchanged file isn't written, and a
// file that moved since the run read it is refused rather than overwritten: the
// swap is what keeps another process's edit — a hand-run `fugaro routing set`
// among others — from being discarded by a write built on the older copy.
func (r *initRun) writeLocalConfig(next *localcfg.Config, path string, old []byte, confirmed bool) error {
	if path == "" {
		// A shared selection has no file; never write to an empty path.
		return userErr("there is no local config file to write (a shared config has none): run fugaro setup to create your own local config")
	}
	// Every write of the local config converges the craft keys first, so
	// `fugaro update` is the whole migration and no other command is one: it
	// adds the credentials and crafts the older account keys name
	// (init_craft_migrate.go). It runs on the config about to be written —
	// after the rest of this run's own changes — and adds nothing to a config
	// that already holds them, so nothing is written twice. What it could not
	// convert is printed where this run reports on the file — with the write,
	// or under the line saying the file is already current — and never before
	// the confirmation: the notes describe the file as it now is, and a config
	// the migration converted whole has none.
	migrationNotes := migrateCraftKeys(next)
	// The document the run read: both halves joined, which is what next was
	// built from; old is kept as the caller read it for the swap below.
	readOld := old
	if old != nil {
		cur, err := localcfg.ReadConfigFile(path)
		if err != nil {
			return userErr("re-reading %s before writing it: %v", path, err)
		}
		old = cur
	}
	keepNewerGeneration(next, old)
	data, err := next.Marshal()
	if err != nil {
		return err
	}
	if r.agentPub != nil && old != nil {
		if data, err = r.agentMinimalWrite(old, data); err != nil {
			return err
		}
	}
	if _, err := localcfg.Parse(data); err != nil {
		return userErr("the new local config: %v", err)
	}
	// What the next read returns, so the comparison and the diff below see the
	// document as the two files will hold it.
	if data, err = localcfg.CanonicalConfig(path, data); err != nil {
		return userErr("the new local config: %v", err)
	}
	r.res.Config = path
	if old != nil && bytes.Equal(old, data) {
		if err := r.splitOneFile(path, old); err != nil {
			return err
		}
		fmt.Fprintf(r.stageDetail(), "The local config %s is up to date.\n", path)
		// The keys the migration cannot convert are named here too: the file is
		// current and still holds them, so they are a state of the file and not
		// a change this run would make. A converged config has no note at all
		// (migrateCraftKeys), so this says nothing about one.
		for _, note := range migrationNotes {
			fmt.Fprintf(r.stageDetail(), "note: %s\n", note)
		}
		return nil
	}
	// The compare-and-swap every other writer of these bytes makes
	// (applySettingsEdit): a file that moved since the bytes this run read it
	// from is one another process edited, and the whole config below was built
	// from this run's own copy — so writing it would discard that edit with no
	// line, which is the loss the owner reported on 2026-12-06 (a
	// `fugaro routing set` entry gone under a converge's write). The edit is the
	// person's and the run repeats: the refusal leaves the file as it is and
	// names the one thing to do. A creation (old == nil) has nothing to compare
	// against and nothing to lose.
	if old != nil {
		if _, moved, err := configMoved(path, readOld); err != nil {
			return userErr("re-reading %s before writing it: %v", path, err)
		} else if moved {
			return userErr("%s changed since this run read it: nothing was written; repeat the command", path)
		}
	}
	// The retired repository account list (T9, D3806): the write below drops it
	// because localcfg.Repo no longer carries the field, and the update owes the
	// owner one line for the credential it removed. It is the update door's own
	// line — every other door writes the file as it always has — and it is said
	// only when the bytes being replaced still carried the key, so a second
	// update over the file is silent.
	if r.o != nil && r.o.doorName() == updateDoor.name {
		if note := dropRepoAccountsNote(old); note != "" {
			fmt.Fprintln(r.w, note)
		}
	}
	// Where the diff goes: it is the account of the write and, where a question
	// is really asked, the question's own content. A run that asks nothing —
	// an answered confirmation, and the gate that stands in for one — keeps it
	// in the log, because the terminal of an update owes a person one line per
	// write and not a wall of YAML (D1354, and the same reason stageDetail
	// exists for every other step): what the file gained is still there to read
	// in the log and in --json.
	diff := r.configWriteAccount()
	if !confirmed && !(r.gateStandsIn() && r.conditions().Agent != "") {
		diff = r.w
	}
	fmt.Fprintf(diff, "The local config %s changes:\n%s", path, lineDiff(string(old), string(data)))
	if !confirmed {
		// The gate stands in for this write where the session is a coding
		// agent's: the file is this machine's own record of what the run
		// converged and not a cloud write, so the session the gate opened the
		// run for writes it and reads the sentence for that reader
		// (initflow.AgentProceeded) — the refusal askOrdinary gives a marked
		// session is for the cloud writes beside this one. Every other session
		// keeps the confirmation it has always had: the person at their own
		// terminal, and the pipe or --json run nobody is at, which the gate
		// never answers for.
		//
		// The step names the write and not a pending action (the run asks
		// nothing, docs/no-prompt-policy): the sentence sits under the diff a
		// person reads, it is the note of the step the gate stands in for, and
		// in the refusing session the undone clause below names what was left.
		what := "the local config " + path + " written as shown"
		if c := r.conditions(); r.gateStandsIn() && c.Agent != "" {
			r.willDo(what)
			fmt.Fprintf(r.stageDetail(), "  %s\n", initflow.AgentProceeded(c.Agent))
		} else if err := r.confirmOrdinary(what, "the local config was not changed", ""); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return userErr("%v", err)
	}
	if old != nil {
		backup, err := backupConfigFile(path, time.Now())
		if err != nil {
			return userErr("backing up the local config: %v", err)
		}
		r.res.Backup = backup
		fmt.Fprintf(r.configWriteAccount(), "backed up the old local config to %s\n", backup)
	} else if err := backupStrayLocalHalf(path, time.Now()); err != nil {
		return userErr("backing up %s: %v", localcfg.LocalHalfPath(path), err)
	}
	if err := localcfg.WriteConfigFile(path, data); err != nil {
		return userErr("writing the local config: %v", err)
	}
	r.noteLocalWrite(old, data)
	fmt.Fprintf(r.stageDetail(), "wrote %s\n", path)
	for _, note := range migrationNotes {
		fmt.Fprintf(r.stageDetail(), "note: %s\n", note)
	}
	if old == nil {
		r.noteSecondProject()
	}
	return nil
}

// splitOneFile moves the local keys a one-file config still holds inline into
// the local half, so an update that changes nothing else leaves none in the
// project file (D4689). The joined bytes are unchanged, so it asks nothing: no
// cloud write is made.
func (r *initRun) splitOneFile(path string, joined []byte) error {
	c := r.conditions()
	// A marked session may write the file only where the gate stands in, as
	// writeLocalConfig requires; otherwise it could not write a changed one.
	if c.Agent != "" && !r.gateStandsIn() {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return userErr("reading %s: %v", path, err)
	}
	project, _, err := localcfg.SplitLocal(raw, localcfg.IsLocalKey)
	if err != nil || bytes.Equal(raw, project) {
		return nil
	}
	if _, err := backupConfigFile(path, time.Now()); err != nil {
		return userErr("backing up the local config: %v", err)
	}
	if err := localcfg.WriteConfigFile(path, joined); err != nil {
		return userErr("writing the local config: %v", err)
	}
	if c.Agent != "" {
		fmt.Fprintf(r.stageDetail(), "  %s\n", initflow.AgentProceeded(c.Agent))
	}
	fmt.Fprintf(r.stageDetail(), "split local keys into %s\n", localcfg.LocalHalfPath(path))
	return nil
}

// noteSecondProject says, once a new project config is written beside
// another, what that means for commands run outside a checkout.
func (r *initRun) noteSecondProject() {
	if names, err := localcfg.Projects(os.Getenv); err == nil && len(names) > 1 {
		fmt.Fprintln(r.w, "note: two project configs now exist; commands outside a checkout need FUGARO_PROJECT=<name> or --project <name> (a checkout's fugaro.yaml project: selects by itself)")
	}
}

// configMoved reports whether the project config at path is no longer the
// joined document a run read as old; cur is what is on disk now.
func configMoved(path string, old []byte) (cur []byte, moved bool, err error) {
	if cur, err = localcfg.ReadConfigFile(path); err != nil {
		return nil, false, err
	}
	return cur, !bytes.Equal(old, cur), nil
}

// reloadOld brings the run's base to the joined file after a step wrote it, so
// the run's later write does not take the file as changed behind its back.
func (e *initEngine) reloadOld() {
	if e.old == nil || e.path == "" {
		return
	}
	if joined, err := localcfg.ReadConfigFile(e.path); err == nil {
		e.old = joined
	}
}

// backupStrayLocalHalf keeps a local half that has no project file beside it:
// a creation writes both halves, and would replace it unseen.
func backupStrayLocalHalf(path string, now time.Time) error {
	lp := localcfg.LocalHalfPath(path)
	local, err := os.ReadFile(lp)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = backupFile(lp, local, now)
	return err
}

// backupConfigFile backs up the project file as it is now and, when there is
// one, its local half; the name returned is the project file's.
func backupConfigFile(path string, now time.Time) (string, error) {
	own, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	backup, err := backupFile(path, own, now)
	if err != nil {
		return "", err
	}
	lp := localcfg.LocalHalfPath(path)
	if local, err := os.ReadFile(lp); err == nil {
		if _, err := backupFile(lp, local, now); err != nil {
			return "", err
		}
	}
	return backup, nil
}

// backupFile writes old next to path as path.bak-<UTC timestamp>, mode
// 0600, never over an existing file.
func backupFile(path string, old []byte, now time.Time) (string, error) {
	base := path + ".bak-" + now.UTC().Format("20060102T150405Z")
	for i := 0; ; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(old); err != nil {
			f.Close()
			return "", err
		}
		if err := f.Close(); err != nil {
			return "", err
		}
		// A removal that fails costs a line, never the write the backup guards.
		for _, w := range pruneBackups(filepath.Dir(path), filepath.Base(path)) {
			fmt.Fprintln(os.Stderr, "warning: "+w)
		}
		return name, nil
	}
}

// writeFileAtomic replaces path with data (mode 0600) through a rename, so
// a failed write never leaves half a config. A symlinked path is written
// through: its target is replaced and the link stays.
//
// The mode is the POSIX half of what keeps the config to its owner, and the
// config is worth keeping: it can carry a budget's firebase_api_key (the
// Budget block in internal/localcfg), and backupFile's copy of the same bytes
// is 0600 for the same reason. It is not claimed to protect them on Windows:
// Go's os.Chmod there sets the read-only attribute and nothing else, so what
// keeps another local user out of the file is the ACL of the directory it
// sits in. **D12 (file modes) is open** in docs/windows-cli/reconciliation.md,
// the Windows CLI gets its release in **Slice 5**, and docs/windows-cli/README.md
// records that a Windows release must not ship without that decision. The long
// form of this note is at the deployer credential in internal/cli/managed_apply.go.
func writeFileAtomic(path string, data []byte) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// lineDiff shows the lines of a that b drops (-) and adds (+), in order,
// from their longest common subsequence.
func lineDiff(a, b string) string {
	x, y := splitLines(a), splitLines(b)
	// lcs[i][j] is the LCS length of x[i:] and y[j:].
	lcs := make([][]int, len(x)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out strings.Builder
	i, j := 0, 0
	for i < len(x) || j < len(y) {
		switch {
		case i < len(x) && j < len(y) && x[i] == y[j]:
			i, j = i+1, j+1
		case j < len(y) && (i == len(x) || lcs[i][j+1] >= lcs[i+1][j]):
			out.WriteString("  + " + y[j] + "\n")
			j++
		default:
			out.WriteString("  - " + x[i] + "\n")
			i++
		}
	}
	return out.String()
}

func splitLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// installationFenceRecorded is whether the installation's own tfvars record the
// managed deployer's fence: the document the workdir holds as this run finds
// it, read before anything prepares that workdir. It is the INSTALLATION's
// record of the fourteen and not the project's mode.
//
// That distinction is the whole point of reading it. Removing the two marks
// that make a project managed (docs/managed-projects/spec.md §10.1, "What makes a project
// managed") does not touch the fourteen the installation holds, and this
// document goes on recording them, because prepare's carry never drops the key.
// A rollback decided from the live creation fact alone would therefore let
// exactly the owner the refusal is written for walk past it — marks off,
// `--forget`, and the state removal takes the fence out of Terraform's state
// while it stays live in the project.
//
// The read is of the file on disk, and it is made where it is so that the
// refusal it decides leaves the file where it is: the preparation that follows
// deletes every file of the earlier run, and a refusal that deleted this one
// would leave the next attempt nothing to be refused from. The error it returns
// is the run's, not a refusal: a document that cannot be read is not a document
// that does not record the fence.
func installationFenceRecorded(lc *localcfg.Config) (bool, error) {
	dir, err := infra.InstallationWorkdir(os.Getenv, lc.GCPProject)
	if err != nil {
		return false, userErr("%v", err)
	}
	vars, err := infra.ReadWorkdirVars(dir, "installation")
	if err != nil {
		return false, userErr("%v", err)
	}
	recorded, err := infra.ManagedDeployerScopedRecorded(vars)
	if err != nil {
		return false, userErr("%v", err)
	}
	return recorded, nil
}

// The two subjects managedForgetRefusal's sentence opens with, one per record.
// Each is a format string whose %s is the project, because the sentence names
// the installation in its own clause ("… and proj-1234's installation holds …").
const (
	// holdsFenceRecorded: the installation's own document carries the key.
	holdsFenceRecorded = "%s's installation holds the managed deployer's fence"
	// holdsFlaggedManaged: the project's label and marker are what answered.
	holdsFlaggedManaged = "%s is flagged managed, and the managed deployer's fence belongs to its installation"
)

// managedForgetRefusal is the sentence `fugaro update --forget` stops with for
// an installation that holds the managed deployer's fence: the rollback is not
// that installation's command, and what it names instead is the owner's work.
//
// Why it is refused rather than run, and why no flag gets past it: the
// installation's own resources include the fence — seven scoped roles and their
// seven conditioned bindings, created by the apply that converges a managed
// project — and the rollback's second phase is one `terraform state rm
// module.installation` over every address the installation holds. The fourteen
// would leave Terraform's state with the rest, live in the project and accounted
// for by nothing: the whole-project inventory the managed apply reads before it
// plans compares the live project with what the installation's states hold, so
// every later run of that project would find the fence unaccounted for, and a
// converge could not put it back — its plan creates roles that already exist.
//
// holds says which of the two records answered, in the sentence's own terms,
// because the two know different things. The installation's own document with
// the key in it knows the fence is the installation's (holdsFenceRecorded). The
// project's marks do not: `fugaro managed flag` writes the label and the marker
// without converging anything, so what they say is that the project is flagged
// managed and that its installation is the managed path's — whose apply is the
// one that converges the fence — and not that the fence is live in the state.
// The sentence holds either way: the fence leaves Terraform's state with the
// rest "wherever the installation holds it".
//
// why names the record that said so, since only one of them is always there to
// answer: the installation's own tfvars, read by the door before anything
// prepares the workdir, or the project's two marks, read by the same door
// through setupCloud (Task 3.0's half: a project whose marks have come off still
// holds the fence, and a document that has lost the key still belongs to a
// project whose marks do not come off by themselves).
//
// The next step is deliberately spelled here rather than left to a document,
// and it is deliberately NOT "take the project out of managed mode": that is the
// undo of the mode, and it leaves the fence where it is — this refusal does not
// lift when the marks come off, because what it refuses is the fence's orphaning
// and not the project's mode. What an installation that holds the fence has is
// the owner's own work in the project, which is what the guide's rollback
// section says of everything the rollback leaves.
func managedForgetRefusal(project, holds, why string) error {
	return userErr("fugaro update --forget is the rollback of an installation from before managed projects, and %s — seven scoped roles and their seven conditioned bindings — so this run stops here: the rollback's second phase removes every address of the installation from Terraform's state, and the fence would leave it with them wherever the installation holds it — live in the project with nothing accounting for it (the inventory the managed apply reads before it plans would find it unaccounted on every later run) and no way to put it back, because a converge's plan creates roles that already exist. %s. The fence is written by the apply that creates the fourteen and carried forward by every run that rewrites the installation's settings, so it is the installation's and not a mode of the project: taking the project out of managed mode does not remove it, and no command of ours does. Nothing of the installation was read, planned or forgotten: not the state bucket, not its outputs, not a plan and not a state removal. What is left for an installation that holds the fence is the owner's own work in the project (docs/managed-projects/spec.md §10.2, \"Rolling back\")",
		fmt.Sprintf(holds, project), why)
}

// forget is the rollback: a guarded apply that turns the log isolation and
// registry cleanup off, then state rm of everything, each confirmed.
func (r *initRun) forget(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, spec infra.InstallationSpec) error {
	// No managed installation reaches this function: both of its records are
	// asked at the run's door, before the workdir this one holds was prepared
	// at all, and either of them answering "managed" is a refusal
	// (runInit, installationFenceRecorded, managedScope,
	// managedForgetRefusal). The reason both are asked up there and not here is
	// that the preparation this engine is set up through rebuilds the tree, so
	// anything decided from it here would be decided after the installation's
	// own tfvars — one of the two records — had already been deleted.
	//
	// What is left here is the rollback of an installation that neither record
	// claims, which is the installation from before managed projects that
	// --forget is for.
	exists, err := infra.CheckStateBucket(ctx, c, spec.Project, spec.StateBucket)
	if err != nil {
		return initErr(err)
	}
	if !exists {
		return userErr("there is no state bucket gs://%s, so no installation state to forget", spec.StateBucket)
	}
	repos, err := infra.RepoStates(ctx, c, spec.StateBucket)
	if err != nil {
		return initErr(err)
	}
	if len(repos) > 0 {
		return userErr("the state bucket still holds repository state (%s; only *.tfstate objects count, not locks): run fugaro update --forget for each repository first", strings.Join(repos, ", "))
	}
	fs := infra.ForgetSpec(spec)
	// fs.ManagedDeployerScoped stays the zero value, and nothing is carried
	// back into it: the refusals at the door are the only answer an
	// installation that holds the fence gets from this command, so a run that
	// reaches this line belongs to a project neither record claims, and its
	// document (the one prepare rewrites) carries no key for the carry in
	// prepare to keep.
	backend, err := prepare(wd, fs, infra.Imports{}, nil, true)
	if err != nil {
		return err
	}
	if err := t.Init(ctx, backend); err != nil {
		return remote(err)
	}
	// The rollback keeps everything but the log isolation declared, the
	// adopted legacy registry included (it can't be deleted, and mustn't
	// be), so it takes adopt_legacy_registry from the state's outputs.
	raw, err := t.Output(ctx)
	if err != nil {
		return remote(err)
	}
	outs, err := infra.DecodeOutputs(raw)
	switch {
	case errors.Is(err, infra.ErrNoOutputs):
		return userErr("the state in gs://%s holds no installation, so there is nothing to forget", spec.StateBucket)
	case err != nil:
		return remote(err)
	}
	fs.AdoptLegacyRegistry = outs.LegacyRegistry != ""
	if _, err := prepare(wd, fs, infra.Imports{}, nil, true); err != nil {
		return err
	}
	changed, err := t.Plan(ctx, infra.PlanFile)
	if err != nil {
		return remote(err)
	}
	// The undelete command this rollback prints names the bucket's own
	// location, and an installation made before this mapping has its bucket in
	// `global` while the spec's own value is place.For's answer for the region
	// (R5, F10). So the location is read off the bucket before the apply
	// deletes it, with discovery's own listing and nothing else: this path
	// runs no discovery, and a read that fails — the Logging API is disabled,
	// say — leaves the spec's value rather than failing a rollback over a
	// message.
	bucketLoc := spec.LogBucketLocation
	if changed {
		plan, err := t.Show(ctx, infra.PlanFile)
		if err != nil {
			return remote(err)
		}
		r.planBlock(plan)
		if err := infra.CheckForgetPlan(plan); err != nil {
			return initErr(err)
		}
		if forgetDeletesLogBucket(plan) {
			if loc, err := infra.LogBucketWhere(ctx, c, spec.Project, spec.Names.Log.Bucket); err == nil && loc != "" {
				bucketLoc = loc
			}
		}
		if err := r.guard(ctx, c, plan, infra.ForgetAllowDelete(plan)); err != nil {
			return err
		}
		counts := infra.CountPlan(plan)
		r.res.Changes = &counts
		if err := r.confirm("rollback step 1 of 2: applies "+counts.String()+": deletes the log isolation (the _Default exclusion, the sink, the view and its grants, the log bucket) and turns registry cleanup off",
			"nothing was applied or forgotten"); err != nil {
			return err
		}
		if err := t.Apply(ctx, infra.PlanFile); err != nil {
			return remote(err)
		}
		r.res.Applied = true
		for _, rc := range plan.ResourceChanges {
			if slices.Contains(rc.Change.Actions, "delete") {
				r.res.Deleted = append(r.res.Deleted, rc.Address)
			}
		}
	} else {
		fmt.Fprintln(r.stageDetail(), "No changes: log isolation and registry cleanup are already off.")
	}
	if err := r.confirm("rollback step 2 of 2: removes every address from Terraform's state (terraform state rm module.installation); it destroys nothing",
		"the state still holds the installation"); err != nil {
		return err
	}
	if err := t.StateRm(ctx, "module.installation"); err != nil {
		return remote(err)
	}
	r.res.Forgotten = true
	fmt.Fprintln(r.w, "Terraform no longer manages the installation; nothing else was destroyed. Restore the backed-up local config and redeploy each job with the M4 binary.")
	if slices.Contains(r.res.Deleted, infra.LogBucketAddress) {
		r.res.Undelete = infra.LogBucketUndelete(spec.Project, bucketLoc)
		r.warn(fmt.Sprintf("the log bucket %s is now pending deletion for 7 days, and its ID can't be reused meanwhile; a migration retried within the week runs this first: %s",
			infra.LogBucket, r.res.Undelete))
	}
	return nil
}

// forgetDeletesLogBucket reports whether the rollback's plan deletes the
// installation's log bucket: the location its undelete command must name is
// read before the apply, so only a plan that deletes one is read for.
func forgetDeletesLogBucket(p *tf.Plan) bool {
	for _, rc := range p.ResourceChanges {
		if rc.Address == infra.LogBucketAddress && slices.Contains(rc.Change.Actions, "delete") {
			return true
		}
	}
	return false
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

// runInitRepo onboards the repository of a checkout: its resources are
// adopted or created, its first images built and its jobs deployed, each
// step confirmed; then the local config records it.
func runInitRepo(r *initRun, args []string) error {
	cmd, o := r.cmd, r.o
	r.holdEarly = true
	defer r.flushEarly()
	defer func() { clear(r.appKeyMem) }()
	r.markTheUpdateReads()
	// The answers file, as on the converge (setup_answers.go): a --repo run
	// asks none of the wizard's questions, and the flags its answers fill are
	// refused by name rather than dropped (installationFlags).
	if err := r.applySetupAnswers(); err != nil {
		return err
	}
	// The place answer is settled exactly as on the converge, so the two doors
	// refuse a --location and a --region that disagree in one sentence
	// (settleLocation). A --repo run refuses --location by name below either
	// way: it creates no installation, so it has no place to choose.
	if err := o.settleLocation(); err != nil {
		return err
	}
	if o.checkApp {
		if err := refuseAppKeyReadInAgent(os.Getenv, checkGitHubAppFlag); err != nil {
			return err
		}
	}
	if err := o.checkRepo(); err != nil {
		return err
	}
	if !o.printVars {
		if err := refuseHTTP2Debug(os.Getenv); err != nil {
			return err
		}
	}
	// The run's own account, opened before anything can print (CL5b): this door
	// converges one root, and its Terraform output is the same flood the
	// converge keeps in a log — two init banners, a line per resource
	// refreshed, and Terraform's whole plan — which the owner met at the
	// terminal on 2026-11-24. The reporter is the converge's, so the two doors
	// cannot disagree about colour, about the log or about what reaches the
	// screen (D1352); the step line for the repository and the refusal a person
	// reads are this door's own, because there is no converge loop here to
	// print one (planBlock, guard).
	r.repoDoor = true
	r.rep, r.repLog = convergeReporter(cmd, o.doorName(), r.repoRedaction)
	r.flushEarly()
	if r.repLog != nil {
		defer func() { _ = r.repLog.Close() }()
	}
	return r.repoEngine(cmd.Context(), repoDir(args), "", false)
}

// repoDir is the checkout `--repo` acts on: its PATH argument, else the working
// directory. One function so the fence and the run it fences resolve the same
// checkout (update_stamp_guard.go).
func repoDir(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return "."
}

// repoRedaction is what a --repo run's log is redacted with, read at each line
// (F6): the values the process held from the start (secretsHeld), and the
// GitHub App key this run typed — the one secret the repository door reads,
// which the pre-check signs with and which is cleared when the run ends. The
// converge's own list is initEngine's slots; this door has no engine, so its
// list is the run's own and holds the same two things.
func (r *initRun) repoRedaction() []string {
	vals := slices.Clone(secretsHeld())
	if len(r.appKeyMem) > 0 {
		vals = append(vals, heldValues(r.appKeyMem)...)
	}
	return vals
}

// billableBuildLeft is the left-for-you for a billable first image build: the
// step that is money, and the one thing repoEngine leaves when the build's
// typed confirmation cannot be had. It is one function because it is one
// prompt, in two wordings that differ only in which command starts it:
// embedded is the converge's repository stage (the checkout), false is
// fugaro update. Both are LeftPrompt, and that is the point — the person
// types the project's name at the build's own prompt, and there is nothing to
// paste that would do it for them. The confirmation matrix
// (setup_refusals_test.go) calls this too, so a change here moves it there.
func billableBuildLeft(embedded bool, door string) initflow.Left {
	if embedded {
		return promptLeft(initflow.Repository, "in the checkout, run the command below: it asks you nothing and builds the images (the first build is billable)", door)
	}
	return promptLeft(initflow.Repository, "run the command below: it asks you nothing and builds the images (the first build is billable)", door, "--repo")
}

// repoEngine is update's engine for the checkout at dir. The converge's
// repository stage runs it too (embedded): then the result is the converge's
// to print, and bin is the terraform its environment check already found.
func (r *initRun) repoEngine(ctx context.Context, dir, bin string, embedded bool) error {
	o, cmd := r.o, r.cmd
	finish := func() error {
		if embedded {
			return nil
		}
		return r.printResult()
	}

	// 1. The checkout, its fugaro.yaml, and the local config.
	if err := o.requireCheckoutProject(ctx, dir); err != nil {
		return err
	}
	// The checkout's file as this run's own removal offer leaves it: the door
	// marked at runInit is what a reader reads it by (AB8b, F22,
	// theUpdateLeavesTheRemoval), not anything this call site remembers.
	root, rf, err := loadCheckoutResolved(ctx, dir, nil, layerOptions{Lenient: true})
	if err != nil {
		return err
	}
	// The engine reads the working tree, which the repository stage has already
	// held to the default branch's file byte for byte (init_repo_target.go):
	// everything below — the gates, the spec and the record — is judged for the
	// document a run checks out.
	cfg := rf.Cfg
	repo, err := checkoutRepo(ctx, root)
	if err != nil {
		return err
	}
	repoURL, err := checkoutURL(ctx, root)
	if err != nil {
		return err
	}
	// This run plans the repository's resources, so the loader below refuses a
	// --region that is not the installation's own (LP8, D3088 as amended): the
	// commands that read a checkout's config without planning do not set this
	// and keep the flag as the per-invocation override it is.
	o.planning = true
	lc, path, old, err := loadRepoConfig(ctx, o, dir)
	if err != nil {
		return err
	}
	r.setProject(lc)
	// setProject first: in an agent session it overlays the owner's published
	// project keys, which the gate judges the checkout by. Both come before the
	// lease, which is a cloud write.
	if !embedded && !o.planOnly && !o.forget && !o.printVars {
		if err := r.gateRepo(ctx, root, lc); err != nil {
			return err
		}
	}
	// The spec is computed before the lease, which is a cloud write: a
	// refused spec reaches no cloud.
	in := infra.Inputs{LC: lc, Repo: repo, Cfg: cfg, FileSetsBaseBranch: fileSetsBaseBranch(rf), RepoURL: repoURL, GitHubAppID: o.githubAppID}
	var spec infra.RepoSpec
	if !o.forget {
		// Every name, before any cloud call: a spec that can't be
		// computed (a GitHub repository without its App ID) stops here.
		if spec, err = infra.Repo(in); err != nil {
			return initErr(err)
		}
	}
	// The repository's workdir is one of the project's (RepoWorkdir is under
	// the same directory the installation's workdir is in), so it is the same
	// lock the converge takes — and a run that reaches here as a stage of one
	// already holds it. Only the door takes it, for the reason
	// runInit.lockWorkdirs states.
	if !embedded {
		// A plan writes nothing, so it takes the workdirs and no lease (R14).
		unlock, err := r.repoLock()(ctx, lc)
		if err != nil {
			return err
		}
		defer unlock()
	}
	r.res.Repo = repo
	if !o.forget {
		// The ceiling and the keys the layer would clamp are the run's own
		// account of what it is about to apply, not the step's line: with a
		// reporter they take its stream (stageDetail), and a run with no log
		// still prints them where it always did (G5). --print-vars is the
		// exception the flag makes: stderr stays the account's, stdout is the
		// tfvars alone.
		w := r.stageDetail()
		if o.printVars {
			w = cmd.ErrOrStderr()
		}
		printCeiling(w, lc, cfg)
	}
	// A repository's root plans none of the job model's retired jobs (J5c,
	// J5d-a): every launch is a profile job, so the root carries no workflow.
	// It is applied to the spec and not to the tfvars alone, because the spec
	// is what names the addresses the retirement is the difference of: a root
	// whose plan carries no workflow while its spec still produces the jobs
	// plans a delete of a deletion-protected job, which no apply makes.
	rootOpts := infra.RepoRootOptions{}
	spec = infra.RepoRootSpec(spec)
	if o.printVars {
		data, err := infra.RepoRootVars(spec, rootOpts)
		if err != nil {
			return err
		}
		// Printed without a cloud call, so without discovery or the
		// readiness gates: stdout stays the tfvars alone.
		fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+printVarsUngated)
		_, err = cmd.OutOrStdout().Write(data)
		return err
	}

	if bin == "" {
		if bin, err = r.checkEnv(lc); err != nil {
			return err
		}
	}
	// The run's own reading of the installation's spec, not installOptions: a
	// config that can no longer compose the job of the default profile this
	// update wrote — its last GitHub repository moved to Bitbucket, or one
	// added on a second App — is refused by that function, and the repository
	// stage is where every later update of such an installation would stop
	// (installSpec).
	inst, err := installOptions(o, lc)
	if err != nil {
		return err
	}
	c, err := newInitClients(ctx, lc)
	if err != nil {
		return err
	}
	if err := r.resourceManager(ctx, c); err != nil {
		return err
	}
	switch exists, err := infra.CheckStateBucket(ctx, c, lc.GCPProject, inst.StateBucket); {
	case err != nil:
		return initErr(err)
	case !exists:
		return noInstallationRefusal(inst.StateBucket)
	}
	slug, err := task.Slug(cfg.Git.Provider, repo)
	if err != nil {
		return userErr("%v", err)
	}
	rdir, err := infra.RepoWorkdir(os.Getenv, lc.GCPProject, slug)
	if err != nil {
		return userErr("%v", err)
	}
	// No repository-level Terraform is prepared here: this run applies no
	// repository root at all (always-shared AS2), and the only two paths that
	// still reach one open the workdir where they need it — the retirement of
	// the root a release behind applied, and --forget of a repository no
	// profile admits (repoRootTerraform).
	r.res.Workdir = rdir
	// The published node, read through the operator's own credentials. It is
	// the one source of whether this repository is proxied (G15), so it is
	// what the spec's bitbucket_proxied fact is read from, and what a local
	// project_secrets entry that disagrees with it is refused against
	// (internal/infra's resolveBitbucketProxied). Read here because
	// internal/infra holds no client that could read it and Repo is a pure
	// function of its Inputs.
	//
	// It reads through repoPolicyRead and not the memoized projectPolicyRead,
	// and that is what makes the first `fugaro update` after a version bump
	// converge in one run: this stage runs before the policy stage, so the node
	// it finds is still written in the version behind, and the carried read
	// (projectpolicy.ReadCarriedForwardShapeFree) hands it over as the
	// migration is about to write it. A strict read refuses that node, and a
	// nil policy here is read by internal/infra as "nothing is proxied" — the
	// repository root would drop bitbucket_proxied and its published image
	// catalog and map, and the second `fugaro update` the HARD RULE forbids
	// would be the one that puts them back. Below projectpolicy.ShapeFreeFloor
	// the carry is refused with the strict read's own answer, because the node
	// behind it needs the operator's republish.
	//
	// A read that FAILS is left to planRepo, which stops the run on the same
	// error — except for a node written by an older release, which planRepo
	// counts as present so the policy stage can migrate it: this side passes
	// nothing then too, until that stage has migrated the node. Passing
	// nothing is the one answer that judges no entry — never an empty node,
	// which would read a node the operator cannot reach as "nothing is
	// proxied" and refuse their entry over it.
	//
	// None of it is conditioned on --plan-only: a disagreement is a
	// contradiction in the configuration, not a change to make, and a plan
	// that cannot be applied is not a plan — so the refusal lands before the
	// plan is written, in every mode.
	//
	// It is read before the forget branch as well as before the spec (M7): a
	// deployed profile admitting this repository is the mark that decides both
	// what this run applies and what --forget has to take away, and --forget
	// reads no spec at all.
	p, found, err := repoPolicyRead(ctx, lc)
	in.Policy = repoPolicyInput(lc, p, found, err)
	policyHoldCause := repoPolicyHoldCause(lc, err)
	if o.forget {
		shared, err := infra.SharedRepoIn(ctx, r.bbProjects(lc), in.Policy, cfg.Git.Provider, repo)
		if err != nil {
			return userErr("%v; nothing was forgotten", err)
		}
		if shared {
			// M7, D2312 as amended: a repository a deployed profile admits has
			// no root of its own for this door to have applied, so removing it
			// is the config change alone.
			if err := r.forgetSharedRepo(ctx, lc, repo, path, old); err != nil {
				return err
			}
			return finish()
		}
		wd, t, err := r.repoRootTerraform(bin, rdir)
		if err != nil {
			if errors.Is(err, infra.ErrNoTree) {
				// The only tree that declares module.repo is the one the release
				// behind applied this repository's root from, and this machine
				// holds no copy of it: an installation that skipped that release
				// is D3457's by-hand removal, so this names it rather than
				// stopping on the workdir's own error. Nothing is confirmed and
				// nothing is read: the rollback did not happen.
				return userErr("no copy of the tree %s's root was applied with is on this machine, so its state cannot be cleared here; remove gs://%s/%s/ by hand",
					repo, inst.StateBucket, infra.RepoStatePrefix(slug))
			}
			return err
		}
		backend, err := wd.WriteBackend(inst.StateBucket, infra.RepoStatePrefix(slug))
		if err != nil {
			return userErr("%v", err)
		}
		if err := r.forgetRepo(ctx, c, t, backend, repo, inst.StateBucket, slug); err != nil {
			return err
		}
		return finish()
	}

	// 2. The installation, and its outputs.
	switch ok, err := infra.InstallationStateExists(ctx, c, inst.StateBucket); {
	case err != nil:
		return initErr(err)
	case !ok:
		return userErr("gs://%s holds no installation state (%s/): run fugaro setup first", inst.StateBucket, infra.StatePrefixInstallation)
	}
	outs, err := r.installationOutputs(ctx, lc, bin, inst.StateBucket)
	if err != nil {
		return err
	}
	r.res.Outputs = &outs
	in.Installation = outs
	if err := checkRepoProject(cfg.Project, outs.ProjectName); err != nil {
		return err
	}
	base := originCheckBase(ctx, lc, repo, rf)
	if w := baseProjectWarning(ctx, root, base, outs.ProjectName); w != "" {
		r.warn(w)
	}
	for _, w := range infra.BaseImageWarnings(lc.BaseImages, outs) {
		r.warn(w)
	}
	// The credentials service's switch, before the spec is built: the record
	// is condition 2 of the switch and carries the third one with it (the
	// routing table's arm for this repository), and the spec reads it out of
	// the local config. Refreshing
	// it afterwards would leave this run planning a held-off root — mounts
	// kept, no invoker grant — while writing a record that tells the next
	// launch the service is there to be used, which is the one state the
	// switch exists to make impossible. The persisted write stays where it is,
	// in writeRepoConfig after the apply, and it writes THIS value — the one
	// the spec was built with — so the record cannot claim a grant the plan
	// did not make. Only this repository's entry moves: it is the only root
	// this door applies.
	//
	// A repository this config does not hold YET — a first onboarding — gets
	// its entry made here, before infra.Repo below reads it, which is the one
	// thing this call must not leave to writeRepoConfig: that runs after the
	// apply, so an entry created there would leave this run planning a
	// held-off root and only the NEXT run's plan switched on (the review of
	// 2026-11-07's fourth round). On main one run sufficed, and one run still
	// does.
	r.recordCredentialsServiceReady(ctx, lc, outs, cfg, in.Policy, repo, cfg.Git.Provider, "", infra.WorkflowAccounts(cfg, lc, repo), policyBudgetMode(in.Policy))
	// Which workflow secrets this installation's record marks copied, read
	// before the spec so the plan it produces is the one this installation can
	// serve: a name the record does not hold keeps its mount, its accessors and
	// its project copy, and the job reads the value itself (IS5's skipped name,
	// IS6). It is the same reader, and the same record, IS13's retirement is
	// decided by; a read that could not be made names nothing, so nothing is
	// dropped — the direction both halves fail in.
	in.CopiedWorkflowSecrets = r.workflowSecretsCopiedForPlan(ctx, lc)
	in.Projects = r.bbProjects(lc)
	if spec, err = infra.Repo(in); err != nil {
		// A failed project lookup skips this repository, never the update.
		var lookup *bbLookupError
		if errors.As(err, &lookup) {
			r.warn(lookup.Error() + "; its entry is left as it was")
			return finish()
		}
		return initErr(err)
	}
	printWorkflowWarnings(r, spec)
	r.warnCatalogSecrets(ctx, lc, spec)
	// Every repository runs on the project's shared jobs now (always-shared
	// AS2): this run enrols it and applies no repository-level Terraform at
	// all, whichever profile admits it and whatever its checkout says. The
	// root is skipped whole — its workdir's plan, its first image builds and
	// the flip's drop, which is judged on the applies that would take a mount
	// away and there are none — while everything the project's records need is
	// still written (enrolSharedRepo).
	//
	// A repository no profile admits is enrolled the same way: the write
	// publishes it and the next read admits it (R1), and retireSharedRoot
	// names it and holds rather than applying its root (init_retire.go).
	//
	// M2, D2303: the root it had before it was shared is retired here, after
	// the enrolment, so that a retirement that is held back costs the update
	// nothing it came to do. retireSharedRoot reads the state itself, because
	// no repository-level Terraform of this run has and the set is the state's
	// whole contents rather than a difference between the state and the
	// configuration.
	//
	// The root-apply path that used to follow this point went with roots/repo
	// under ground-rules UO6: no repository root is planned, applied or
	// destroyed from here any more, and the retirement reaches the one a
	// release behind applied through repoRootTerraform.
	if err := r.enrolSharedRepo(ctx, lc, spec, cfg, path, old); err != nil {
		return err
	}
	if err := r.retireSharedRoot(ctx, c, bin, rdir, lc, in.Policy, policyHoldCause, spec, inst.StateBucket, slug, rootOpts, r.retireByItself()); err != nil {
		return err
	}
	if !embedded {
		// The converge's repository stage carries this line as its own
		// outcome (repositoryStage's did); the door has no stage, so the
		// engine says it here.
		fmt.Fprintln(r.w, r.enrolmentNote)
	}
	return finish()
}

// requireCheckoutProject refuses, before any cloud call, a checkout whose
// fugaro.yaml has no project:, naming what to add when a project config is
// selectable.
func (o *initOptions) requireCheckoutProject(ctx context.Context, dir string) error {
	co, err := checkoutProject(ctx, dir)
	if err != nil || co == nil || co.Project != "" {
		return err
	}
	name := "<name>"
	if _, lc, err := selectFrom(o.cloud, nil, false); err == nil && lc != nil {
		name = lc.Name
	}
	return userErr("fugaro.yaml has no `project:`; add `project: %s` (fugaro config example shows it)", name)
}

// printVarsUngated is update --print-vars's warning: the values it
// prints skip discovery and the readiness gates.
const printVarsUngated = "these values are ungated: no discovery or readiness check ran, so every workflow has deploy_job = true (and so does the check), " +
	"its job uses the new image path (which may not be built yet), and its account gets the new display name " +
	"(an adopted bootstrap account would be renamed); adopt a repository through fugaro update, not by applying these"

// printVarsUngatedInstallation is fugaro setup --print-vars's warning: the
// values it prints skip discovery.
const printVarsUngatedInstallation = "these values are ungated: no discovery ran, so adopt_legacy_registry is false even when the bootstrap's legacy registry exists and is ours " +
	"(a plan from these values would try to create it, and nothing imports what exists); set up the installation through fugaro setup, not by applying these"

// printVarsNoBudget is fugaro setup --print-vars's warning about the budget: an
// ordinary run carries the block from the installation's own two records (R5,
// docs/managed-flag-ergonomics/reconciliation.md), and this path reads no cloud
// by design, so the values it prints hold no budget block even for an
// installation that has an alert. Printed only where the run was given no
// budget flag: with --budget the block is in the document, from the flags.
const printVarsNoBudget = "the budget alert this installation holds is not in these values: --print-vars reads no cloud, so the amount and currency an ordinary run carries from the project's creation fact, " +
	"and the billing account it carries from the installation's state, are missing (apply these and the alert would be deleted; pass --budget, --budget-currency and --billing-account to print it)"

// loadRepoConfig selects the project config the first run wrote, with
// --gcp-project and --region applied. The checkout that selects it is
// dir's, the one being onboarded, not the working directory's.
func loadRepoConfig(ctx context.Context, o *initOptions, dir string) (lc *localcfg.Config, path string, old []byte, err error) {
	return loadRepoConfigAt(ctx, o, dir, checkoutProject)
}

// loadRepoConfigReadOnly is loadRepoConfig for the one caller that must write
// nothing — `fugaro update --check` (U10): the checkout is resolved, so
// looking at it does not remember it (checkoutProject's one side effect),
// which is the same split the reader that must not write takes
// (config list --json, resolveCheckout).
func loadRepoConfigReadOnly(ctx context.Context, o *initOptions, dir string) (lc *localcfg.Config, path string, old []byte, err error) {
	return loadRepoConfigAt(ctx, o, dir, resolveCheckout)
}

// loadRepoConfigAt is both of them: at is the checkout the selection is
// resolved through, and its only difference is the writing.
func loadRepoConfigAt(ctx context.Context, o *initOptions, dir string, at func(context.Context, string) (*localcfg.Checkout, error)) (lc *localcfg.Config, path string, old []byte, err error) {
	co, err := at(ctx, dir)
	if err != nil {
		return nil, "", nil, err
	}
	cloud := o.cloud
	cloud.originDir = dir // the origin that selects is the checkout's, not the working directory's
	sel, lc, err := selectFrom(cloud, co, false)
	if err != nil {
		return nil, "", nil, err
	}
	if err := refuseSharedWrite(sel); err != nil {
		return nil, "", nil, err
	}
	// The installation's own region, read before the announcement applies the
	// typed one: a run that plans converges a repository of an installation
	// that exists, so the config's region is what the typed one is refused
	// against (o.planning); a run that only reads the config keeps --region as
	// the per-invocation override it is (LP8, D3088 as amended).
	own := lc.Region
	if err := announce(o.cloud, sel, lc); err != nil {
		return nil, "", nil, err
	}
	if o.planning {
		if err := refuseAnotherRegion(o, own); err != nil {
			return nil, "", nil, err
		}
	}
	if o.name != "" && o.name != lc.Name {
		return nil, "", nil, userErr("--name %s is not the selected project %s", o.name, lc.Name)
	}
	if old, err = localcfg.ReadConfigFile(sel.Path); err != nil {
		return nil, "", nil, userErr("reading the project config: %v", err)
	}
	return lc, sel.Path, old, nil
}

// checkoutRepo returns the checkout's owner/name, from its origin.
func checkoutRepo(ctx context.Context, root string) (string, error) {
	cmd := gitCmd(ctx, root, "remote", "get-url", "origin")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", &ExitError{Code: ExitUserError, Err: fmt.Errorf("reading the checkout's origin: %w: %s", err, strings.TrimSpace(stderr.String()))}
	}
	repo, ok := repoFromOrigin(strings.TrimSpace(string(out)))
	if !ok {
		return "", &ExitError{Code: ExitUserError, Err: errors.New("cannot tell the repository (owner/name) from the checkout's origin")}
	}
	return repo, nil
}

// checkoutURL is the checkout's origin as an https URL without
// credentials, which the builds and the daily check clone.
func checkoutURL(ctx context.Context, root string) (string, error) {
	out, err := gitCmd(ctx, root, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", userErr("no origin remote in the checkout %s", root)
	}
	u := image.HTTPSOrigin(strings.TrimSpace(string(out)))
	if !strings.HasPrefix(u, "https://") {
		return "", userErr("origin %s has no https form to clone from", gcp.RedactURL(u))
	}
	return u, nil
}

// repoPolicyInput is infra.Inputs.Policy from the repository stage's own node
// read (repoPolicyRead): nil when no node was read — the read failed, or the
// config names no database address for policyReadWith to read (which answers
// not-found then, the same as a project that published nothing) — and an empty
// node when the read succeeded and the project has published no policy. Only
// the second refuses a local entry that proxies a repository the node does not
// admit: an operator whose config has lost budget.rtdb_url has read no node,
// and the node they cannot reach must not be taken for one that proxies
// nothing.
func repoPolicyInput(lc *localcfg.Config, p *projectpolicy.Policy, found bool, err error) *projectpolicy.Policy {
	switch {
	case err != nil, lc.Budget == nil || lc.Budget.RTDBURL == "":
		return nil
	case !found:
		return &projectpolicy.Policy{}
	}
	return p
}

// repoPolicyHoldCause is why repoPolicyInput answered nil, as the one line R2
// prints when the retirement holds: which read failed, or the config that
// names no database address at all. repoPolicyInput discards the read's error,
// so the retirement cannot recover it and the door names it here instead.
func repoPolicyHoldCause(lc *localcfg.Config, err error) string {
	switch {
	case err != nil:
		return fmt.Sprintf("the project's policy could not be read (%v)", err)
	case lc.Budget == nil || lc.Budget.RTDBURL == "":
		return "the local config names no budget.rtdb_url"
	}
	return ""
}

// installationOutputs reads the installation root's outputs from its
// state, which is the repository root's input. It runs in a workdir of its
// own, leaving the installation's workdir as it is.
func (r *initRun) installationOutputs(ctx context.Context, lc *localcfg.Config, bin, stateBucket string) (infra.InstallationOutputs, error) {
	dir, err := infra.InstallationOutputsWorkdir(os.Getenv, lc.GCPProject)
	if err != nil {
		return infra.InstallationOutputs{}, userErr("%v", err)
	}
	wd, t, err := r.terraform(bin, dir, "installation")
	if err != nil {
		return infra.InstallationOutputs{}, err
	}
	backend, err := wd.WriteBackend(stateBucket, infra.StatePrefixInstallation)
	if err != nil {
		return infra.InstallationOutputs{}, userErr("%v", err)
	}
	if err := t.Init(ctx, backend); err != nil {
		return infra.InstallationOutputs{}, remote(err)
	}
	// The rollback's state rm leaves the root's outputs behind, so outputs
	// alone don't say the installation is managed: its resources do.
	st, err := t.ShowState(ctx)
	if err != nil {
		return infra.InstallationOutputs{}, remote(err)
	}
	if !st.Managed() {
		return infra.InstallationOutputs{}, userErr("the installation's state in gs://%s manages nothing (the installation was forgotten, by fugaro update --forget): run fugaro setup first", stateBucket)
	}
	raw, err := t.Output(ctx)
	if err != nil {
		return infra.InstallationOutputs{}, remote(err)
	}
	outs, err := infra.DecodeOutputs(raw)
	switch {
	case errors.Is(err, infra.ErrNoOutputs):
		return infra.InstallationOutputs{}, userErr("the installation's state in gs://%s has no outputs: run fugaro setup first", stateBucket)
	case err != nil:
		return infra.InstallationOutputs{}, remote(err)
	}
	// Every job carries the project's name, which only the installation's
	// outputs give: setup --name names an installation first.
	if outs.ProjectName == "" {
		return infra.InstallationOutputs{}, userErr("the installation has no project name; an operator runs fugaro setup --name %s first (see docs/m9-budget-and-dashboard/spec.md §13.1)", lc.Name)
	}
	// An installation applied before the tag mover role existed doesn't
	// output it; the repository's grant of it would fail at apply.
	if outs.RoleIDs.TagMover == "" {
		return infra.InstallationOutputs{}, userErr("the installation's state in gs://%s predates the tag mover role (its outputs have no role_ids.tag_mover): run fugaro setup first", stateBucket)
	}
	return outs, nil
}

// planRepo is one discover, gate, plan, guard, confirm and apply of the
// repository root. It returns the spec Readiness resolved (ready: what the
// apply below just wrote, whose resolved secret IDs the caller's first
// builds read back instead of resolving them again, B1) and what the
// readiness gates found missing. first says whether this is the run's first
// plan, whose notes are shown.
//
// Before any of that (review finding, 0.7.0 safety fix round 2): a
// checkout: clone workflow's job must never come to exist while the gate
// is shut, because then no fugaro release could run one — so this refused
// outright, before any cloud call, rather than letting Terraform create a
// job a launch would only catch later, and only if the launch still decides
// clone from this same checkout (run.go's checkoutConfig does not, once the
// job is already deployed). cloneShipped has been true since 0.9.0 shipped
// the flip, so the call below is a no-op on every spec today; it and its
// reason stay for the flip-back the constant's comment describes.
// --plan-only skipped the refusal so the plan could still be shown;
// --print-vars never reaches planRepo at all.
func (r *initRun) planRepo(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, spec infra.RepoSpec, lc *localcfg.Config, opts infra.RepoRootOptions, first bool) (infra.RepoSpec, []infra.Missing, error) {
	if !r.o.planOnly {
		if err := refuseClonesNotShipped(spec.Name, selfCommand()+" "+r.o.doorName()+" --repo", "deploy", cloneWorkflowNames(spec.Workflows)); err != nil {
			return infra.RepoSpec{}, nil, err
		}
	}
	// KS15 (R7, D3005): the repository's own model containers whose newest
	// value the credentials service's bundle already holds and which no job
	// mounts are released before anything reads the spec -- the discovery
	// below (which may not adopt one back), the plan's repo.secrets, and the
	// retirement set, which is what turns each into a state removal, an apply
	// and a delete through Secret Manager's API. The read answers nothing on
	// every run that may not release, so the ordinary update is unchanged.
	spec = spec.RetireCopiedModelSecrets(r.copiedModelSecrets(ctx, lc, spec))
	im, ex, err := infra.DiscoverRepo(ctx, c, spec)
	if err != nil {
		return infra.RepoSpec{}, nil, initErr(err)
	}
	// Whether the project has published a policy decides whether the jobs
	// must be able to read one (D11): the database is read with the
	// operator's own credentials, which only this side holds.
	if ex.PolicyExists, err = r.policyMemo().exists(ctx, lc); err != nil {
		return infra.RepoSpec{}, nil, initErr(err)
	}
	if first {
		for _, n := range im.Notes {
			r.warn(n)
		}
		// A detail is the same run's knowledge with nothing for the operator
		// to do about it -- a grant the plan neither makes nor withdraws -- so
		// it goes to the log and to --json and never onto their screen.
		for _, d := range im.Details {
			r.detailOnly(d)
		}
	}
	ready, missing, err := infra.Readiness(ctx, c, spec, ex, r.o.planOnly, r.o.doorName())
	if err != nil {
		return infra.RepoSpec{}, nil, initErr(err)
	}
	vars, err := infra.RepoRootVars(ready, opts)
	if err != nil {
		return infra.RepoSpec{}, nil, err
	}
	if err := wd.WriteVars(vars); err != nil {
		return infra.RepoSpec{}, nil, userErr("writing the tfvars: %v", err)
	}
	if err := infra.WriteImports(wd.Root, im); err != nil {
		return infra.RepoSpec{}, nil, userErr("writing the imports: %v", err)
	}
	// The retirement, read once, from the run's first plan (design §3.1a,
	// §4.2): the state, the labels, the union, the summary -- and, where the
	// run may make it, the whole guarded flow in place of the ordinary plan
	// below. It has to be here, before t.Plan: in the case that matters no
	// plan exists until the protected addresses have left the state.
	// rets outlives the block: a plan that aborts on prevent_destroy is
	// told whether the aborting address is one of them (retireAborted).
	var rets []infra.Retirement
	if first && !r.retired {
		var err error
		rets, err = r.readRetirements(ctx, c, t, ready)
		if err != nil {
			return infra.RepoSpec{}, nil, err
		}
		if len(rets) == 0 {
			// Nothing to retire is the run's own settlement, and the record
			// says so: an empty set replaces a previous update's, so the
			// console's project screen never draws the older set as the last
			// update's own. It is written when this run's plan is through and
			// not here: a run that stops after this line -- a guard refusal, a
			// confirmation that was not given, a plan that aborted on
			// prevent_destroy, a failed apply -- has read the same empty set
			// and settled nothing, and the previous update's rows, which are
			// kept nowhere else, stand (recordRetiredNothing, recordUpdate).
			r.retireNone = true
		}
		if len(rets) > 0 {
			r.retired = true
			// A managed project retires this set by itself (issue #1794): no
			// prompt, no typed confirmation, no flag, because the whole
			// upgrade is the one command the user knows. It answers false for
			// every set that is not all derived addresses of this repository,
			// for an unmanaged project and for a session the gate cannot
			// confirm.
			auto, err := r.retireManaged(ctx, c, t, wd, ready, rets, opts, im)
			if err != nil {
				return infra.RepoSpec{}, nil, err
			}
			if auto {
				r.recordUpdate(ctx, lc, rets)
				return ready, missing, nil
			}
			// A managed project's own verdict stands, the addresses it
			// refuses included: the gate is what tells this project's data
			// from the resources fugaro made, it asks for a person's terminal
			// itself, and the flag that used to overrule it is gone (UO4a).
			// The run falls to the refusal below, which is what a plain run
			// on such a project has always read.
			//
			// A project nothing flags retires it with the two typed
			// confirmations in the gate's place (UO4a, D3421): the flag that
			// used to ask for this run is gone, so what it asked for is what
			// a plain update does wherever a person is at the terminal to
			// confirm it. A run nobody can ask -- --json, a pipe, a coding
			// agent's session -- retires nothing, which the summary above
			// has already named along with what is left to retire.
			if !r.gateUnderway() && r.retireByItself() {
				if err := r.retirePlan(ctx, c, t, wd, ready, rets, opts, im); err != nil {
					return infra.RepoSpec{}, nil, err
				}
				r.recordUpdate(ctx, lc, rets)
				return ready, missing, nil
			}
			// The gate, and it is the two cases the design names and no
			// more: a job the state still holds whose own values say
			// deletion_protection = true, after its variant left the
			// configuration, cannot be finished by any apply. --plan-only
			// removes nothing and refuses nothing here: it prints the
			// summary and carries on to the read-only plan.
			if blocked := blockingJobs(r.retireState, rets); len(blocked) > 0 && !r.o.planOnly {
				return infra.RepoSpec{}, nil, retireRefusal(blocked)
			}
		}
	}
	// The cycle the retry runs again (propagationRetry): the repository root's
	// plan, gate and apply. Every pass plans afresh, so a retry after an API
	// Google has not caught up with applies what the new plan holds and never
	// the saved plan of the failed attempt. stop is a cycle that ended without
	// applying: this root's plan-only and "no changes" ways out.
	var stop bool
	cycle := func(ctx context.Context) (*tf.Plan, error) {
		changed, err := t.Plan(ctx, infra.PlanFile)
		if err != nil {
			// A plan Terraform refuses on a prevent_destroy resource is the one
			// failure a retirement gets its own words for (design §3.3): the
			// summary was printed above, and Terraform's text stays in the
			// workdir, so nothing is hidden, only re-framed.
			if preventDestroyAbort(err) {
				return nil, retireAborted(rets, preventDestroyAddress(err), wd.Root)
			}
			return nil, remote(err)
		}
		if !changed {
			r.res.Changes = &infra.PlanCounts{}
			fmt.Fprintf(r.stageDetail(), "No changes: %s matches the plan.\n", spec.Name)
			// Nothing was applied, so nothing was retired: only a set the read
			// proved empty is settled by a plan that changed nothing, because a
			// non-empty one is settled by the apply below, which is what deletes
			// it (recordUpdate).
			r.recordRetiredNothing(ctx, lc)
			stop = true
			return nil, nil
		}
		plan, err := t.Show(ctx, infra.PlanFile)
		if err != nil {
			return nil, remote(err)
		}
		r.planBlock(plan)
		fmt.Fprintln(r.w, im.Bindings.String())
		counts := infra.CountPlan(plan)
		// The managed gate first, and the guard and the confirmation only when it
		// does not admit this plan (D1016, update_managed.go). A repository root
		// is one of Fugaro's own too, so it is judged by the same cover and the
		// same guard the installation's roots are.
		gated, err := r.gateStep(ctx, t, im.Keys(), r.coverOf(r.coverReasons), nil, nil, nil)
		if err != nil {
			return plan, err
		}
		if gated {
			r.res.Changes = &counts
		} else {
			// The flag's list and the update's own removals, in one call
			// (infra.OwnRemovalsAllowDelete): the credential flips'
			// accessor deletes — the proxied token's, the model
			// credentials', the fetched class's and the S4 build flip's,
			// one rule over the spec — and the grants this update
			// re-points, whose container or service moved under them
			// (that half is infra.RepointedGrantAllowDelete). Both are fugaro's own
			// decision, and the ordinary path — the one a project that is
			// not managed takes — may not owe the user a flag or a second
			// command for either (CLAUDE.md's HARD RULE; the switch in
			// init_retire.go's retireManaged is the managed path's own).
			// A re-point is the one such removal a plain run could not be
			// told to make: the retirement's list is bounded to the
			// addresses this spec no longer produces, so --retire can
			// never name one, and a managed project's refusal names no
			// flag at all — which is what left the owner's run of
			// 2026-11-27 holding a command its own guard refused. Every
			// other change in this plan is judged exactly as it was.
			allowed := infra.OwnRemovalsAllowDelete(plan, spec)
			if err := r.guard(ctx, c, plan, allowed); err != nil {
				if _, deferred := r.guardDeferred(err); deferred {
					// D3450, at a repository root: nothing of it is applied and
					// the next update removes the job once the run executing on
					// it has finished.
					return plan, nil
				}
				return plan, err
			}
			r.res.Changes = &counts
			if r.o.planOnly {
				fmt.Fprintln(r.w, r.planOnlyLine(filepath.Join(wd.Root, infra.PlanFile)))
				stop = true
				return plan, nil
			}
			// The step's own words state the apply it takes and not a pending
			// action: nothing is typed at it (docs/no-prompt-policy), and the
			// refusing session's undone clause is what says it did not happen.
			what := counts.String() + " applied to " + spec.Name
			if !first {
				what += ", deploying the images just built"
			}
			if err := r.confirmPlanned(what, "nothing was applied", plan, r.notCovered(plan, im.Keys())); err != nil {
				return plan, err
			}
		}
		if err := r.applyAndRecord(ctx, t); err != nil {
			return plan, err
		}
		r.res.Applied = true
		return plan, nil
	}
	if err := propagationRetry(ctx, r.w, "the repository step", cycle); err != nil {
		return infra.RepoSpec{}, nil, err
	}
	if stop {
		return ready, missing, nil
	}
	// The third way a retirement's address goes away, and the last moment its
	// record can be written: a set the run left to the ordinary plan is
	// settled by the apply above, which is what deletes it. rets is non-empty
	// here exactly for that case -- the two flows that retire by themselves
	// returned long before this line, and the later plan of a run that built
	// images has no read of its own -- so the record is written from the same
	// read (recordUpdate). A run that had nothing to retire is the other half
	// of the same moment: its plan is through too, and that is what its empty
	// set was waiting for (recordRetiredNothing).
	if len(rets) > 0 {
		r.recordUpdate(ctx, lc, rets)
	} else {
		r.recordRetiredNothing(ctx, lc)
	}
	return ready, missing, nil
}

// cloneWorkflowNames are the distinct workflow names among ws whose resolved
// checkout is clone, sorted. The checkout mode retires (CF2c, D3440): every
// workflow is baked now, so the answer is empty, and the gate that reads it is
// a no-op.
func cloneWorkflowNames(ws map[string]infra.WorkflowSpec) []string {
	return nil
}

// cloudBuilder is the Cloud Build client the builds need. Tests replace
// newCloudBuilder.
type cloudBuilder interface {
	Wait(ctx context.Context, id string, poll time.Duration) (gcp.BuildResult, error)
	// Status reads one build's status without waiting for it. A catalog build
	// lease names the build its holder submitted, and a machine waiting on the
	// lease asks this whether that build is still running (UP2, D3465).
	Status(ctx context.Context, id string) (string, error)
}

var newCloudBuilder = func(ctx context.Context, lc *localcfg.Config) (cloudBuilder, error) {
	b, err := gcp.NewBuilder(ctx, gcpOptions(lc), lc.BuildRegion())
	if err != nil {
		return nil, err
	}
	return b, nil
}

// printMissing prints what the repository still needs: each secret's fugaro
// secrets set command, as the bootstrap printed them, and each workflow's
// other gates.
func (r *initRun) printMissing(spec infra.RepoSpec, versions map[string]bool, missing []infra.Missing, needKey bool) {
	steps := infra.SecretCommands(spec, versions, selfCommand(), r.o.doorName(), quoteWord)
	if !needKey {
		// This run never calls Anthropic, so the key is not missing: it gates
		// nothing (infra.NeedsBuild skips it), the job deploys without it, and
		// nothing about it may be listed as missing -- not here, and not in
		// the --json result, which is the same list. The rule is the one
		// init's own secrets stage asks (needsAnthropicKey).
		steps = slices.DeleteFunc(steps, func(st infra.SecretStep) bool { return st.Optional })
	}
	var other []string
	for _, m := range missing {
		// Secrets are listed as commands below.
		if m.Kind != infra.MissingSecret {
			other = append(other, m.String())
		}
	}
	if len(steps) == 0 && len(other) == 0 {
		return
	}
	fmt.Fprintf(r.w, "Still missing for %s:\n", spec.Name)
	for _, o := range other {
		fmt.Fprintln(r.w, "  "+o)
	}
	var cmds []string
	if len(steps) > 0 {
		fmt.Fprintln(r.w, "  Store each secret with its commands, run in your own terminal window one line at a time; the value comes from stdin or a hidden prompt, never argv:")
		for _, st := range steps {
			fmt.Fprintf(r.w, "  %s: %s\n", st.Name, oneLine(st.What))
			for _, c := range st.Commands {
				fmt.Fprintln(r.w, "    "+c)
				cmds = append(cmds, c)
			}
		}
		fmt.Fprintln(r.w, "  Then rerun "+selfCommand()+" "+r.o.doorName()+" --repo when they are stored.")
	}
	r.res.Missing = append(other, cmds...)
}

// writeRepoConfig adds the repository to the local config's repos, or
// updates its entry, keeping everything else.
func (r *initRun) writeRepoConfig(ctx context.Context, lc *localcfg.Config, spec infra.RepoSpec, cfg *config.Config, path string, old []byte) error {
	next := *lc
	next.Repos = maps.Clone(lc.Repos)
	if next.Repos == nil {
		next.Repos = map[string]localcfg.Repo{}
	}
	key := repoConfigKey(lc, spec.Name)
	prev := lc.Repos[key]
	next.Repos[key] = repoEntryFrom(spec, cfg, prev)
	if prev.Vertex && !next.Repos[key].Vertex {
		// The table no longer sends this repository to Vertex: the record a
		// previous update wrote out of the vertex default a file naming no auth
		// resolved to (UsesVertex) converges in place, and this line is the whole
		// of what the operator sees of it.
		r.note(fmt.Sprintf("%s no longer reaches Vertex: its record is cleared", oneLineCLI(spec.Name)))
	}
	if spec.UsesVertex() && !lc.UsesVertex() {
		// The installation enables the API from the recorded repositories,
		// and this is the first.
		r.warn(spec.Name + " authenticates its agent through Vertex AI, which the installation has not enabled: rerun " + r.o.doorProgram() + " once the local config records it, which enables the Vertex AI API")
	}
	if err := r.writeLocalConfig(&next, path, old, r.res.Applied); err != nil {
		return err
	}
	if !r.o.planOnly {
		r.publishSharedConfig(ctx, &next)
	}
	return nil
}

// repoEntryFrom is the local config's repos entry for spec, built from the spec
// and the repository's own fugaro.yaml. The checkout's door (writeRepoConfig)
// and a plain update's own enrolment pass (convergeSharedEnrolments) are this
// one function, so the two doors cannot disagree about an entry.
//
// A repository names no account of its own (D3806), so this write carries no
// account list over: an account's reach is its own allow_data_to.
func repoEntryFrom(spec infra.RepoSpec, cfg *config.Config, existing localcfg.Repo) localcfg.Repo {
	return localcfg.Repo{
		Provider:    spec.Provider,
		BaseBranch:  spec.BaseBranch,
		Workflows:   slices.Sorted(maps.Keys(cfg.Workflows)),
		GitHubAppID: spec.GitHubAppID,
		Vertex:      spec.UsesVertex(),
	}
}

// repoConfigKey is the key repo holds in the local config's repos: the entry
// already there whose canonical form (task.CanonicalRepo, which folds the
// provider's spelling) is repo's, else repo itself. A repository is written
// through the key it already has, so an entry written by another provider's
// spelling is updated rather than duplicated, and the two readers of the
// credentials-service record — the spec built from the local config and this
// door's own write — name the same entry.
func repoConfigKey(lc *localcfg.Config, repo string) string {
	want, err := task.CanonicalRepo(repo)
	if err != nil {
		return repo
	}
	for _, k := range slices.Sorted(maps.Keys(lc.Repos)) {
		if c, err := task.CanonicalRepo(k); err == nil && c == want {
			return k
		}
	}
	return repo
}

// forgetRepo is the repository's rollback: every address leaves
// Terraform's state, after a confirmation, and nothing is destroyed. The
// emptied state object goes too (the state bucket must be versioned, so it
// can be restored), so the installation's rollback no longer counts the
// repository. It decides from the state's resources, not its outputs
// (state rm leaves those), so a run that stopped after state rm finishes
// on the next one.
func (r *initRun) forgetRepo(ctx context.Context, c *infra.Clients, t *tf.TF, backend map[string]string, repo, stateBucket, slug string) error {
	if err := t.Init(ctx, backend); err != nil {
		return remote(err)
	}
	st, err := t.ShowState(ctx)
	if err != nil {
		return remote(err)
	}
	managed := st.Managed()
	objects, err := infra.RepoStateObjects(ctx, c, stateBucket, slug)
	if err != nil {
		return remote(err)
	}
	where := "gs://" + stateBucket + "/" + infra.RepoStatePrefix(slug) + "/"
	if !managed && len(objects) == 0 {
		return userErr("the state under %s holds nothing of %s, so there is nothing to forget", where, repo)
	}
	if len(objects) > 0 {
		switch versioned, err := infra.StateBucketVersioned(ctx, c, stateBucket); {
		case err != nil:
			return remote(err)
		case !versioned:
			return userErr("gs://%s has no object versioning, so the state object of %s could not be restored once deleted; turn versioning on (gcloud storage buckets update gs://%s --versioning) and rerun; nothing was forgotten",
				stateBucket, repo, stateBucket)
		}
	}
	what := fmt.Sprintf("removes every address of %s from Terraform's state (terraform state rm module.repo), then deletes its state object under %s (kept as a noncurrent version); it destroys nothing", repo, where)
	if !managed {
		what = fmt.Sprintf("the state of %s manages nothing any more (an earlier --forget stopped after state rm): deletes its state object under %s (kept as a noncurrent version); it destroys nothing", repo, where)
	}
	if err := r.confirm(what, "nothing was forgotten"); err != nil {
		return err
	}
	if managed {
		if err := t.StateRm(ctx, "module.repo"); err != nil {
			return remote(err)
		}
	}
	deleted, err := infra.ForgetRepoState(ctx, c, stateBucket, slug)
	if err != nil {
		return remote(fmt.Errorf("%w; Terraform no longer manages %s, so rerun fugaro update --forget to finish", err, repo))
	}
	r.res.Forgotten = true
	r.res.Deleted = deleted
	fmt.Fprintf(r.w, "Terraform no longer manages %s; nothing was destroyed. Its jobs, accounts, secrets and grants stay as they are.\n", repo)
	return nil
}

// forgetSharedRepo is --forget for a repository a deployed profile admits (M7,
// D2312 as amended): it leaves the local config and the shared config is
// published again, which is what takes it out of the profile's allow_repos —
// and that is the whole removal, because this door applied no root of its own
// to take out of Terraform's state.
//
// Nothing is destroyed and nothing is retired here: the jobs a root of its own
// deployed before the profile admitted it are M2's to retire, behind the
// guard that release carries (this task only stops applying). The repository's
// secret containers, its registry and its state object stay exactly where the
// ruling leaves them (D2313, D2406), and no state is read: a shared
// repository's state object is not this door's to delete, and a run that
// reached forgetRepo with one would report "the state holds nothing of it, so
// there is nothing to forget" over a removal that has something to do.
//
// No confirmation is asked, and that is the same fact: nothing is deleted and
// nothing is destroyed, so this is the inverse of the write that enrols the
// repository (writeRepoConfig) rather than a rollback of an apply.
func (r *initRun) forgetSharedRepo(ctx context.Context, lc *localcfg.Config, repo, path string, old []byte) error {
	next := *lc
	next.Repos = maps.Clone(lc.Repos)
	key := repoConfigKey(lc, repo)
	if _, ok := next.Repos[key]; !ok {
		return userErr("%s is not one of %s's repositories, so there is nothing to forget", repo, lc.Name)
	}
	delete(next.Repos, key)
	if err := r.writeLocalConfig(&next, path, old, false); err != nil {
		return err
	}
	if !r.o.planOnly {
		r.publishSharedConfig(ctx, &next)
	}
	r.res.Forgotten = true
	r.enrolmentNote = fmt.Sprintf("%s left the local config; no repository-level Terraform ran, and nothing was destroyed: its jobs, accounts, secrets and grants stay as they are", oneLineCLI(repo))
	fmt.Fprintf(r.stageDetail(), "%s\n", r.enrolmentNote)
	return nil
}

// enrolSharedRepo is the apply-free enrolment of a repository on the project's
// shared jobs (always-shared AS2, D2312 as amended): the whole of what a
// repository's onboarding is once its root is not applied. The profile's
// allow_repos, the project sync and the policy are the writeRepoConfig below
// (its publishSharedConfig is the project sync, and the profile's list is
// derived from the config it writes).
//
// Nothing of the repository root is reached: no plan, no first image build and
// no flip drop (there is no apply that could take a mount away). The root a
// profile admitted the repository away from is retired by M2's own flow, which
// repoEngine runs after this one (retireSharedRoot).
func (r *initRun) enrolSharedRepo(ctx context.Context, lc *localcfg.Config, spec infra.RepoSpec, cfg *config.Config, path string, old []byte) error {
	// M1's warning (D2313), once for the repository and not once per name: a
	// repository declaring secrets: keeps its containers and mounts, and no run
	// of it mounts one. `fugaro validate` prints the same sentence, and the
	// converge's secrets stage says it for the names it therefore does not
	// take; this is the door's own line, where `fugaro update` has no
	// stage before it to say it.
	var lookupNote []config.Problem
	for _, p := range config.RepoSecretsWarnings(cfg, workflowSecretAdmitted(ctx, lc, spec.Provider, spec.Name, false, &lookupNote)) {
		r.warn(p.Path + ": " + p.Message)
	}
	for _, p := range lookupNote {
		r.warn(p.Message)
	}
	r.enrolmentNote = fmt.Sprintf("enrolled %s with no repository-level Terraform: it runs on the project's shared jobs, so this run planned and applied nothing of its own (D2312)", oneLineCLI(spec.Name))
	if r.o.planOnly {
		r.enrolmentNote = fmt.Sprintf("enrols %s with no repository-level Terraform: it runs on the project's shared jobs (D2312)", oneLineCLI(spec.Name))
		return nil
	}
	// Step 8 of the path that applies a root, and the whole of this one: the
	// local config entry (the App ID, the workflows, the provider) and the
	// project sync.
	return r.writeRepoConfig(ctx, lc, spec, cfg, path, old)
}

// printCeiling says what update is about to apply as the repository's
// ceiling (the project config's budget) and, when the checkout's fugaro.yaml
// has a budget block, which of its keys the ceiling would clamp.
func printCeiling(w io.Writer, lc *localcfg.Config, cfg *config.Config) {
	budget := ceilingLayer(lc)
	if !reflect.DeepEqual(budget, policy.Layer{}) {
		fmt.Fprintf(w, "Budget ceiling for %s from project %s: %s\n", cfg.Project, lc.Name, ceilingText(budget))
	}
	// The gate is the file's own policy, governance included: a file whose only
	// policy is a governance: block is one the layer's governance can clamp, and
	// setsPolicy knows only the budget keys. The line above is the budget's
	// alone, though: a project whose layer carries governance and no budget has
	// no ceiling to state, and "none (no cap, ...)" would read as one.
	if !setsPolicy(cfg) && cfg.Governance == nil {
		return
	}
	// The ceiling the merge is held against is the run's own (runCeiling),
	// governance included: the project layer's block with Fugaro's figures
	// filled in, so a governance value this file writes looser than the run's
	// ceiling is one the run clamps and is named here too. The line above
	// stays the budget's — ceilingText says nothing about governance, and a
	// project with no budget has no ceiling to announce.
	for _, ig := range policy.Merge(runCeiling(lc, cfg), runner.FileLayer(cfg)).Ignored {
		p := clampWarning(ig)
		fmt.Fprintf(w, "  fugaro.yaml %s: %s\n", p.Path, p.Message)
	}
}

func (r *initRun) readFromCloud(keys ...string) {
	if r.convergeRead == nil {
		r.convergeRead = map[string]bool{}
	}
	for _, k := range keys {
		r.convergeRead[k] = true
	}
}
