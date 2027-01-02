package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	crm "google.golang.org/api/cloudresourcemanager/v1"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// newBackendsCmd is `fugaro backends`: which compute backend an installation
// runs its jobs on (design docs/compute-backend/spec.md §4.4, plan
// 2026-10-19-compute-backend.md Task 8 step 3, P7: the design asks for the
// command "when a second backend exists", and a second backend is what Task 8
// adds).
//
// It is a read of the project config and of the seam's own names, and it calls
// no cloud API: the question "which backend does this project use?" is answered
// by localcfg, offline, which is the whole reason the design wanted a command
// rather than a doctor line.
func newBackendsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "backends",
		Aliases: []string{"backend"},
		Short:   "List the compute backends an installation can run its jobs on",
		Args:    cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			return userErr("unknown backends subcommand; want ls, use or opt-out (see fugaro backends --help)")
		},
	}
	cmd.AddCommand(newBackendsLsCmd(), newBackendsUseCmd(), newBackendsOptOutCmd())
	return cmd
}

// selectableBackends are the backends a project config may name, in the order
// `fugaro backends ls` prints them: exactly the two names the seam defines
// (internal/backend/backend.go). They are written as the seam's constants
// rather than as strings, and the opener map that registry opens from is held
// against this list by TestBackendsLsListsTheOpenerMapsNames, so a name the
// seam can open and this command does not print -- or the reverse -- fails
// there.
//
// backend.Local is deliberately not here. It is the invocation's own platform
// (backend.LocalPlatform's name), not a backend a project selects: internal/
// localcfg refuses it as a `backend:` value ("not a known backend"), and
// openCloudFor builds no opener for it.
var selectableBackends = []string{backend.CloudRun, backend.CloudBatch}

type backendsOptions struct {
	cloud  cloudOptions
	asJSON bool
}

func (o *backendsOptions) addFlags(cmd *cobra.Command) {
	addCloudFlags(cmd, &o.cloud)
	cmd.Flags().BoolVar(&o.asJSON, "json", false, "print machine-readable output")
}

// backendsListDoc is fugaro backends ls --json's shape: the names a project
// config may select, in the order the command prints them, and which one this
// project selected. Backend is "" and Complete is false when no project config
// could be selected, the same two fields accountsListDoc carries for the same
// reason (review finding, task 9b round 2): a --json caller must be able to
// tell "this project names no backend, so it runs on the default" from
// "selection failed and nothing here is authoritative".
type backendsListDoc struct {
	Backends []backendsEntry `json:"backends"`
	// Project and Backend are the selected project and the name its config
	// selects (localcfg.Config.Backend, which answers backend.CloudRun for a
	// config that names none), both "" when nothing was selected.
	Project string `json:"project,omitempty"`
	Backend string `json:"backend,omitempty"`
	// Complete is false when selection failed for a reason other than an
	// explicit --config/--project/$FUGARO_CONFIG/$FUGARO_PROJECT.
	Complete bool   `json:"complete"`
	Note     string `json:"note,omitempty"` // the selection failure, when Complete is false
}

type backendsEntry struct {
	Name string `json:"name"`
	// InUse is true for the name the project's own config selects. At most one
	// entry has it, and with no project selected none does.
	InUse bool `json:"in_use"`
}

func newBackendsLsCmd() *cobra.Command {
	var o backendsOptions
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List the compute backends this fugaro knows and which one the project uses",
		Long: `List the compute backends a project config's backend: key may name, and
which one the selected project uses:

  cloud-run    Cloud Run jobs (the default, and the one every installation
               runs on today)
  cloud-batch  Cloud Batch jobs, one VM per run (the VM backend)

A config that names no backend runs on cloud-run. A config that names
cloud-batch is ACCEPTED: fugaro doctor reports the Batch checks for an
installation that selects it -- the Compute and Batch APIs, the preloaded boot
image and the socket gid it records beside it, the network and subnetwork a
run's VMs are placed in, the log isolation, the run accounts and their grants,
the price table and the reaper -- and FAILS until every one of them passes.
What doctor does is report: fugaro run reads none of those checks, so it does
not hold a launch back, and an installation that selects the name before it is
provisioned runs anyway (its output stays in _Default and its VMs are left to
the job's own duration). Run fugaro doctor first, rather than reading a green
one as a fence around the launcher.

This is a local, read-only lookup: it reads the project config and the backend
names internal/backend defines, and it calls no cloud API. With --json it
prints one object instead of two lines, carrying the list, the selected project
and the name its config selects.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return backendsLs(cmd, o)
		},
	}
	o.addFlags(cmd)
	return cmd
}

// newBackendsUseCmd is `fugaro backends use <name>`: the command that selects
// the backend, and the one line `fugaro setup --provision-batch` ends with
// points here. The stage writes the batch block and applies the compute root
// and does NOT select the backend -- every launch of the installation would
// move onto VMs, and the reaper deletes there -- so selecting it is this
// command, at the owner's own hands.
//
// The write is one key of the local project config, through the same door
// `project routing` writes through (yamledit, then projectConfigEditLocal:
// every comment and every other byte of the file is kept, the write is atomic
// and the file is backed up first), and it asks nothing (the no-prompt policy:
// no y/N, no --yes).
//
// What fences it, and what does not:
//
//   - selecting cloud-batch is refused until the installation has passed the
//     Batch half of `fugaro doctor` -- the same checks, read here against the
//     config this write would leave behind, and the block's own absence with
//     them (backendsUseGate). Two families are deliberately not among the
//     refusals: the checks only `fugaro update` puts right (R14), and the
//     block's opt-in fact, which is this command's own subject and not the
//     provisioning's. Without that refusal this command would be a way to put
//     every launch of an installation onto VMs that no compute root
//     provisioned, which is the state the gate exists to close (design
//     compute-backend.md §4.4, §8.1 task 9).
//   - selecting it is a WIDENING of this installation (a run's job gets a VM,
//     and on that VM a Docker daemon, which the design's §1 says is root on its
//     host), so it is the coding-agent refusal's class (settingsEdit.Typed):
//     no coding agent's session writes it, and the owner's own terminal reads
//     what it widens and writes it. Selecting cloud-run is a narrowing and is
//     the ordinary write.
//   - the selection an OPERATOR makes is the installation opting in (R2,
//     D3110): it is the command that writes the block's opt-in fact and
//     publishes it, and the update that applies the compute root for it is the
//     line it ends with. Any other person's selection is local to their own
//     machine and opts nothing in, and the line they read says whose step the
//     opt-in is.
//   - neither the gate nor the widening holds a LAUNCH back: `fugaro run` reads
//     no doctor check, so an installation whose selection and provisioning have
//     drifted apart elsewhere still launches. This command cannot drift: the
//     selection it writes is one the checks passed for.
func newBackendsUseCmd() *cobra.Command {
	var o backendsUseOptions
	cmd := &cobra.Command{
		Use:   "use <cloud-run|cloud-batch>",
		Short: "Select the compute backend this project runs its jobs on",
		Long: `Select the backend this project's runs are launched on, by writing the
backend: key of the selected project's own config:

  cloud-run    Cloud Run jobs (the default, and the one every installation
               runs on today)
  cloud-batch  Cloud Batch jobs, one VM per run (the VM backend)

The installation must already be provisioned for cloud-batch: its config has to
carry a batch block -- the block fugaro setup --provision-batch writes, which
names the machine type, the boot image, the network, the subnetwork and the
account a run's VMs are built from -- and fugaro doctor's Batch checks have to
pass. Selecting the name before either is refused, because a launch on an
installation that is not provisioned there fails at create: nothing was
written, and the refusal names what doctor reports and what fixes it.

The checks whose fix is fugaro update alone do not refuse the selection: the
run accounts' grants and the link's read are what the compute root the update
applies creates, and selecting the backend is what starts that work. Such a
selection ends with one line naming fugaro update as its next step.

An operator's selection is the installation opting IN: it writes the batch
block's opt-in fact and publishes it for every machine of the installation.
Anyone else's selection is local to their own machine, opts nothing in, and
says so.

Selecting cloud-run is never refused: it is the default, and it is the
direction back. It does not withdraw the opt-in fact.

The switch is one key of one file, two for an operator (the opt-in fact beside
it): every comment and every other byte of the project config is kept, the old
file is backed up, and the write is atomic. Nothing is asked and nothing
confirmed -- the checks above are what stands in front of the change -- and a
coding agent's session does not write cloud-batch at all (run it yourself; it
is the same fence the provisioning step carries).

The change reaches the next run at once, and every launch of the installation
follows it: on cloud-batch a run's job is a VM with a Docker daemon, so a
workflow that needs Docker can run, and that VM and its job are the reaper's to
sweep.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runBackendsUse(cmd, args[0], o)
		},
	}
	// The settings family's two aiming flags (settingsAimFlags): the write lands
	// in the config of the project they name rather than in whichever one the
	// machine's environment would have picked, which is what a live check's
	// `--project fugaro` needs and what a machine with several installations
	// needs. They are the family's, not --gcp-project/--region: nothing here
	// reads a region or a GCP project from the command line, and a flag that
	// looked like it did would be one an owner would use to aim a write it does
	// not aim.
	settingsAimFlags(cmd, &o.project, &o.config)
	return cmd
}

func runBackendsUse(cmd *cobra.Command, name string, o backendsUseOptions) error {
	if !slices.Contains(selectableBackends, name) {
		return userErr("backend %s: this installation may run on %s, and nothing else (fugaro backends ls lists them)", pluginwire.Printable(name), strings.Join(selectableBackends, " or "))
	}
	sel, lc, err := settingsAimedLocalFile(settingsWriteOptions{project: o.project, config: o.config}, "fugaro backends use")
	if err != nil {
		return err
	}
	// A selection the config already makes is not written again: the effective
	// name is what a launch reads (a config that names none runs on cloud-run),
	// so the answer here is that there is nothing to select -- and no redundant
	// key is written into the file to say it. An operator selecting cloud-batch
	// for an installation that is not opted in still has the fact to write.
	optsIn := name == backend.CloudBatch && !lc.Batch.OptedIn() && backendsUseOperator(cmd.Context(), lc)
	if lc.Backend() == name && !optsIn {
		fmt.Fprintf(cmd.OutOrStdout(), "this installation already runs on %s: %s is unchanged\n", name, sel.Path)
		return nil
	}
	// Whether this selection is the installation opting in, or one machine
	// choosing where its own runs go (R2): an operator's is the installation's,
	// and an identity the lists do not place is nobody's operator.
	optIn := false
	if name == backend.CloudBatch {
		optIn = backendsUseOperator(cmd.Context(), lc)
		if err := backendsUseGate(cmd.Context(), lc, optIn); err != nil {
			return err
		}
	}
	old, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: sel.Path})
	if err != nil {
		return err
	}
	next, err := yamledit.SetScalar(old, []string{"backend"}, name)
	if err == nil && optIn {
		// The opt-in fact, written beside the name it is about: the block is
		// this installation's and the fact in it is the installation's answer,
		// so the operator's own selection is what writes it -- and the publish
		// below is what every other machine reads it off (R2, R3, R15).
		next, err = yamledit.SetScalar(next, []string{"batch", "opt_in"}, localcfg.BatchOptInOn)
	}
	if next, err = workspaceEditResult(sel.Path, next, err); err != nil {
		return err
	}
	e := settingsEdit{
		Old:     old,
		New:     next,
		What:    backendsUseWhat(sel.Path, name),
		Command: "fugaro backends use " + name,
	}
	if name == backend.CloudBatch {
		// The widening: a run's job is a VM of its own with a Docker daemon on
		// it, which the design's §1 is about (that daemon is root on the host
		// running this installation's code), and this selection is what moves
		// every launch of the installation onto it.
		e.Typed = true
		e.TypedWhy = fmt.Sprintf("this moves every launch of %s onto Cloud Batch: a run's job is a Compute Engine VM, one per run, with the Docker daemon of a Container-Optimized OS boot image available to it through a bind-mounted socket -- so a run that asks for Docker gets root on the host that runs this installation's code (design compute-backend.md §1) -- and the reaper is what sweeps the VMs and jobs this installation leaves behind (nothing else does)", lc.Name)
	}
	if err := projectConfigEditLocal(cmd, lc, sel, e); err != nil {
		return err
	}
	if optIn {
		backendsUsePublishOptIn(cmd, next)
	}
	if yamledit.Changed(old, next) {
		fmt.Fprintf(cmd.OutOrStdout(), "%s\n", backendsUseAfter(name, lc.Name))
	}
	// One line for what the selection leaves the person to do: the update that
	// applies the compute root an opt-in calls for (R2), or the operator whose
	// step the opt-in is. A selection that needs neither -- cloud-run, which
	// every installation may always go back to -- says nothing here.
	switch {
	case name != backend.CloudBatch:
	case optIn:
		fmt.Fprintf(cmd.OutOrStdout(), "%s\n", backendsUseUpdateNext)
	default:
		fmt.Fprintf(cmd.OutOrStdout(), "%s\n", backendsUseNeedsAnOperator)
	}
	return nil
}

// newBackendsOptOutCmd is `fugaro backends opt-out`: the explicit command R16
// gives an operator to withdraw the installation's Cloud Batch opt-in fact
// (D3111). Its name is this task's to settle (R16), and it is `opt-out` beside
// `use`, because the two are the two writers of the one fact: selecting the
// backend is the opt-in when an operator makes the selection, and this is the
// opt-out.
//
// Why a command of its own and not a second name of `use`:
//
//   - **Selecting cloud-run is a machine's own choice and nothing more.** A
//     person may run their own launches on Cloud Run without touching the
//     installation's fact (R16), and an installation may be opted in while a
//     machine of it runs on the other backend. If the selection withdrew the
//     fact, a teammate's local `backends use cloud-run` would opt the whole
//     installation out, and every other machine with it.
//   - **Withdrawing is an operator's own answer**, like opting in, and it is
//     refused to anyone the lists do not place.
//   - **It is refused while a Batch run is in flight**, queued jobs included,
//     because the update the withdrawal calls down applies the compute root with
//     the grants off (BR21, R16) and those grants are what that run claims with
//     and is served by.
//
// It asks nothing (the no-prompt policy): the write is one key of one file and
// the operator's own explicit command, and the fences are what stands in place
// of a confirmation.
func newBackendsOptOutCmd() *cobra.Command {
	var o backendsUseOptions
	cmd := &cobra.Command{
		Use:   "opt-out",
		Short: "Withdraw this installation's Cloud Batch opt-in (an operator's)",
		Long: `Withdraw the installation's Cloud Batch opt-in fact, by writing
batch.opt_in: withdrawn in the selected project's own config and publishing
it, so every machine of the installation reads the withdrawal:

  - Only an operator can run it: the fact is the installation's, and an
    identity the lists do not place is refused.
  - It is refused, with the reason, while a Batch run of the installation is
    in flight (a queued job included): a later fugaro update applies the
    compute root with the Batch grants off, and without them a run cannot
    claim or be served. The runs in flight are read the way the update reads
    them, so no Batch API call is made.
  - Selecting cloud-run on a machine does NOT withdraw the fact: that is one
    machine's choice of where its own launches go, and the installation stays
    opted in. This command is the only writer of a withdrawal.

After it, a launch on Cloud Batch is refused before anything is created,
where this machine's block or the published copy says withdrawn; the fix is
to opt in again with 'fugaro backends use cloud-batch'. A machine with a
local config follows the published fact at its own 'fugaro update', which
also takes the Batch grants off (R16, O19). The command asks nothing and
confirms nothing.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runBackendsOptOut(cmd, o)
		},
	}
	// The same two aiming flags as the selection, and no others: nothing here
	// reads a region or a GCP project from the command line.
	settingsAimFlags(cmd, &o.project, &o.config)
	return cmd
}

// runBackendsOptOut is the command itself, in the order its fences are read:
// who is asking, whether there is a fact to withdraw, and whether a Batch run of
// the installation is in flight. Nothing is written until all three pass, so a
// refused opt-out leaves the file and the runs bucket exactly as they were.
//
// It is a narrowing and never a widening: an installation with Batch off runs
// nothing it could not run before, so the write carries no typed mark and the
// coding agent's fence that guards `backends use cloud-batch` does not guard
// this. What stands in front of it is the operator's own identity and the run in
// flight.
func runBackendsOptOut(cmd *cobra.Command, o backendsUseOptions) error {
	sel, lc, err := settingsAimedLocalFile(settingsWriteOptions{project: o.project, config: o.config}, "fugaro backends opt-out")
	if err != nil {
		return err
	}
	// The operator first, before any read the refusal would need: a person the
	// lists do not place is told that, and not about the installation's runs
	// (R16).
	if !backendsUseOperator(cmd.Context(), lc) {
		return userErr("refusing to opt out: only an operator of %s can withdraw its Cloud Batch opt-in (R16); this identity is on no operators list", lc.Name)
	}
	// A config with no batch block was never provisioned for Cloud Batch, and
	// writing a fact into it would leave a block that names no machine and no
	// network. There is nothing to withdraw.
	if lc.Batch == nil {
		return userErr("refusing to opt out: %s carries no batch block, so there is no opt-in to withdraw; run fugaro setup --provision-batch first", lc.Name)
	}
	if err := backendsOptOutInFlightRefusal(cmd.Context(), lc); err != nil {
		return err
	}
	old, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: sel.Path})
	if err != nil {
		return err
	}
	// The fact's third state, written and never removed (C1, D3111): an
	// installation that opted out is told apart from one that never opted in,
	// and the box that holds the block is this machine's own file, the same file
	// the selection writes.
	next, err := yamledit.SetScalar(old, []string{"batch", "opt_in"}, localcfg.BatchOptInWithdrawn)
	if next, err = workspaceEditResult(sel.Path, next, err); err != nil {
		return err
	}
	e := settingsEdit{
		Old:     old,
		New:     next,
		What:    backendsOptOutWhat(sel.Path, lc.Name),
		Command: "fugaro backends opt-out",
	}
	if err := projectConfigEditLocal(cmd, lc, sel, e); err != nil {
		return err
	}
	backendsPublishOptIn(cmd, next, localcfg.BatchOptInWithdrawn, "opt-out")
	fmt.Fprintf(cmd.OutOrStdout(), "%s\n", backendsOptOutAfter(lc.Name))
	return nil
}

// backendsOptOutInFlightRefusal is R16's in-flight fence: a Batch run of the
// installation that is in flight — a queued job is one, its VM not yet built —
// makes the withdrawal wait, because the update it calls down takes away the
// grants that run claims with and is served by.
//
// It reads the runs the way the retiring update reads them (batchRunsInFlight,
// internal/cli/init_compute.go): the registry the update's own note reads, plus
// the runs bucket's launch records, narrowed to the runs whose launch record
// names Cloud Batch — no Batch API call, so no new permission (R16, U9). Both
// halves of the answer refuse: a count that could not be read is not an empty
// one, and the withdrawal is the write that calls the removal down.
func backendsOptOutInFlightRefusal(ctx context.Context, lc *localcfg.Config) error {
	n, read, why := batchRunsInFlight(ctx, lc)
	switch {
	case !read:
		return userErr("refusing to opt out: the runs in flight could not be read (%s), so a Batch run among them is unknown; nothing was written (R16)", why)
	case n > 0:
		return userErr("refusing to opt out: %s in flight (queued jobs included) would lose what they claim with; nothing was written, so retry when none is (R16)", runsPhrase(n))
	}
	return nil
}

// backendsOptOutWhat is the sentence the write prints before it writes: the file
// it lands in and what the withdrawal does, so an operator reading the diff
// knows what changed.
func backendsOptOutWhat(path, project string) string {
	return fmt.Sprintf("withdraw %s's Cloud Batch opt-in in %s: launches on it are refused until a fugaro update takes the Batch grants off", project, path)
}

// backendsOptOutAfter is what the operator reads once the fact is written and
// published: whose launches are refused and until when, and what a machine with a
// local config does (R16, O19). It names opting in again as the fix, and the
// command that does it.
func backendsOptOutAfter(project string) string {
	return fmt.Sprintf("opted out: Cloud Batch launches of %s are refused until an operator opts the installation in again ('fugaro backends use cloud-batch'); a machine with a local config follows the published fact at its own fugaro update", project)
}

// backendsUseUpdateNext is the one line an operator's selection of Cloud Batch
// ends with: the fact is written and published, and what is left is the update
// that applies the compute root the fact calls for (R2, R6). It is a fixed
// sentence and not a builder: it names one command and no state of the
// installation, and every reader of it has the same next step.
const backendsUseUpdateNext = "fugaro update is the next step: it applies the compute root this selection calls for, and every launch is refused until it has run"

// backendsUseNeedsAnOperator is what a selection by anyone who is not an
// operator ends with (R2): the write landed on this machine and nowhere else,
// and the fact that makes the installation launch is an operator's to write.
// It names the opt-in and not the update: naming a followed-up command as the
// reader's own step is the hand-off the acceptance forbids, and this reader is
// not the one who takes the step either way.
const backendsUseNeedsAnOperator = "this selection is local to this machine: an operator must opt the installation in"

// backendsUseOperator reports whether the person running this command is an
// operator of the installation, read off the list the launcher grants are built
// from (lc.Terraform.Operators, roles.go) and the identity localcfg.Me answers
// with. It decides two things and grants nothing: whether this write carries
// the opt-in fact, and whether the fact is published. An identity the CLI
// cannot tell is on no list -- a person the lists do not place is not an
// operator -- and the selection is then the local one.
func backendsUseOperator(ctx context.Context, lc *localcfg.Config) bool {
	me, err := lc.Me(ctx)
	if err != nil {
		return false
	}
	return operatorMember(meMember(me), lc.Terraform.Operators)
}

// backendsUsePublishOptIn is backendsPublishOptIn for the selection's own fact.
func backendsUsePublishOptIn(cmd *cobra.Command, next []byte) {
	backendsPublishOptIn(cmd, next, localcfg.BatchOptInOn, "opt-in")
}

// backendsPublishOptIn publishes the opt-in fact an operator's write has just
// left in the machine's own file (R2, R15, R16): the block is the
// installation's, and a machine's own file is not where a teammate's launch
// reads the fact -- the published copy is (R3). fact is the value the writer
// wrote -- localcfg.BatchOptInOn for a selection and
// localcfg.BatchOptInWithdrawn for the opt-out -- and what names it in the
// warning. The write of the file has already landed and is the person's own
// choice, so nothing here fails the command: a publish that cannot be made is a
// line, and what the person reads beside it is the update that comes next.
func backendsPublishOptIn(cmd *cobra.Command, next []byte, fact, what string) {
	warn := func(m string) { fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: %s\n", m) }
	after, err := localcfg.Parse(next)
	if err != nil {
		warn("the shared config was not published: the file this write left does not read back: " + err.Error())
		return
	}
	if _, _, err := publishSharedOptIn(cmd.Context(), after, fact, warn); err != nil {
		warn("the " + what + " was not published, so no machine of the installation reads it yet: " + err.Error())
	}
}

// backendsUseOptions are `fugaro backends use`'s flags: the settings family's
// two aiming flags (settingsAimFlags) and nothing else. There is no --yes: this
// write asks nothing, and the checks in front of it are what stands in place of
// a question.
type backendsUseOptions struct {
	project string
	config  string
}

// backendsUseWhat is the sentence the write prints before it writes. It names
// the file and the backend, and not the effective "from": a config that carries
// no backend: key runs on cloud-run, and printing that as the value the file
// held would be a value the file never carried.
func backendsUseWhat(path, to string) string {
	return fmt.Sprintf("point %s at %s: its runs are launched on %s from the next run on", path, to, to)
}

// backendsUseAfter is what the owner reads once the selection is written: where
// every run of the installation goes from now on, and the command that puts it
// back.
func backendsUseAfter(name, project string) string {
	if name == backend.CloudRun {
		return fmt.Sprintf("every run of %s is launched on Cloud Run from now on (fugaro backends use %s moves it back to Cloud Batch)", project, backend.CloudBatch)
	}
	return fmt.Sprintf("every run of %s is launched on Cloud Batch from now on: one VM per run, with a Docker daemon, and that VM and its job are the reaper's to sweep (fugaro backends use %s moves it back to Cloud Run)", project, backend.CloudRun)
}

// backendsUseGate refuses selecting cloud-batch for an installation that has
// not passed the Batch half of `fugaro doctor`. It reads the checks themselves
// (doctorBatchChecks) and not a second derivation of the same facts, at the
// strictness doctor's own gate fails at -- every failing check counts, warning
// or not, because this very command is the installation selecting the backend.
//
// It reads them against the config this write would LEAVE BEHIND and not the
// one it reads: the selection is what the write does, and the checks are the
// state it produces -- the installation this command leaves behind is the one
// whose checks the operator has to hear, and a check that answers for the
// installation as it is today answers for a different one.
//
// A config that carries no batch block at all is refused before any of that, in
// this command's own words: the finding the checks would answer with says the
// installation SELECTS cloud-batch, which is not yet true of the file, and what
// an owner in that state has to do is the provisioning.
//
// optIn is whether this selection is an operator's, and so carries the block's
// opt-in fact (R2): the world the checks are read against is the file this
// write leaves, and for an operator that file carries `in` -- so the fact's own
// check passes for the selection that writes it, rather than refusing the one
// command that can answer it.
func backendsUseGate(ctx context.Context, lc *localcfg.Config, optIn bool) error {
	if lc.Batch == nil {
		return userErr("refusing to select %s: this installation's config carries no batch block, so nothing on this machine knows the machine type, the boot image, the network or the account a run's VMs would be built from, and every launch on it would fail at create. Provision it first: fugaro setup --provision-batch writes the block and applies the compute root, then repeat this command", backend.CloudBatch)
	}
	c, err := crm.NewService(ctx, doctorAPIOpts(lc, lc.Endpoints.ResourceManager)...)
	if err != nil {
		return remote(err)
	}
	// A copy, so that evaluating the checks leaves the config this command was
	// handed exactly as it was: nothing below writes it, and the write that
	// follows is the command's own.
	selected := *lc
	selected.BackendName = backend.CloudBatch
	if optIn {
		block := *lc.Batch
		block.OptIn = localcfg.BatchOptInOn
		selected.Batch = &block
	}
	// No selection: this is the command that writes a machine's own config, and
	// the checks answer for the installation that write leaves behind.
	fails := backendsUseRefusals(doctorBatchChecks(ctx, localcfg.Selection{}, &selected, c))
	if len(fails) == 0 {
		return nil
	}
	// The first few, in doctor's own words and with each one's own fix: a
	// refusal carrying fifteen paragraphs is unreadable, and the command that
	// prints them all is one line for the owner to run.
	const shown = 3
	named := make([]string, 0, shown)
	for _, f := range fails[:min(shown, len(fails))] {
		named = append(named, f.ID+": "+f.Problem+" (fix: "+f.Fix+")")
	}
	more := ""
	if len(fails) > shown {
		more = fmt.Sprintf(", and %d more", len(fails)-shown)
	}
	return userErr("refusing to select %s: %d of fugaro doctor's Batch checks do not pass for this installation -- %s%s. Selecting the backend before they pass would move every launch onto VMs nothing provisioned for it, so nothing was written. Run fugaro doctor to see every one of them, fix what each one names, and repeat this command", backend.CloudBatch, len(fails), strings.Join(named, "; "), more)
}

// backendsUseRefusals is doctor's own refusal list at this command's strictness
// (doctorRefusals, so the two cannot disagree about which checks count) with
// the two families a selection may leave standing:
//
//   - the checks only `fugaro update` puts right (doctorCheck.updateFix, R14):
//     the run accounts' roles and `actAs` for accounts the root has not been fed
//     yet, and the credentials service account's read for the link. Selecting
//     the backend is what STARTS that work -- the update applies the root where
//     the published block is opted in (R2) -- so a selection held back by it is
//     one that can never be made, which is the state F32 found.
//   - the block's opt-in fact, whose fix is this same command: an operator's
//     selection writes it (and the world it is read in carries it, so the check
//     passes for them anyway), and a person who is not one selects locally and
//     reads the fact's own sentence, which names an operator's selection (R2,
//     R3). Nothing a launch on that machine can do is unsafe: the fact's absence
//     refuses the launch, with its own fix.
//
// Everything else refuses exactly as it did: an installation that would put its
// launches on VMs nothing provisioned for them is what the gate is for.
func backendsUseRefusals(checks []doctorCheck) []doctorCheck {
	fails := doctorRefusals(checks, true)
	return slices.DeleteFunc(fails, func(c doctorCheck) bool {
		return c.updateFix || c.ID == "batch-opt-in"
	})
}

// backendsConfig is the project config selected for fugaro backends ls, nil
// when none is: the same offline selection internal/cli/accounts.go's
// accountsConfig makes, for the same reason -- it must never fall back to the
// shared config published to the runs bucket (selectProject's sharedOK path),
// because that would be a network call for a command billed as offline, and a
// backend is not a fact the shared config carries anyway.
//
// note is "" when lc is authoritative, and names the selection failure
// otherwise, for the caller to carry into backendsListDoc, so a --json caller
// can tell "this project selects the default backend" from "couldn't tell".
func backendsConfig(cmd *cobra.Command, o cloudOptions) (lc *localcfg.Config, note string, err error) {
	ctx := cmd.Context()
	co, err := checkoutProject(ctx, "")
	if err != nil {
		return nil, "", err
	}
	sel, lc, err := selectFrom(o, co, false)
	if err != nil {
		explicit := o.config != "" || o.project != "" || os.Getenv("FUGARO_PROJECT") != "" || os.Getenv("FUGARO_CONFIG") != ""
		if explicit {
			return nil, "", err
		}
		note = backendSelectionNote(err)
		fmt.Fprintf(cmd.ErrOrStderr(), "note: %s\n", note)
		return nil, note, nil
	}
	return lc, "", announce(o, sel, lc)
}

// backendSelectionNote is the note the operator (stderr) and a --json caller
// (backendsListDoc.Note) both read when no project could be selected. Its text
// goes through pluginwire.Printable for the same reason the project name does:
// it carries a selection failure's own message, and that message can quote a
// name out of a file this process did not write — a local config or a shared
// config a stranger can write — so a control character in one must not reach
// the terminal (or, through the --json document, a caller's own printer) raw.
func backendSelectionNote(err error) string {
	return pluginwire.Printable(fmt.Sprintf("no project config could be selected, so which backend this project uses is unknown (the list below is every backend a project may name) (%v)", err))
}

func backendsLs(cmd *cobra.Command, o backendsOptions) error {
	lc, note, err := backendsConfig(cmd, o.cloud)
	if err != nil {
		return err
	}
	project, inUse := "", ""
	if lc != nil {
		project, inUse = lc.Name, lc.Backend()
	}
	return printBackends(cmd.OutOrStdout(), project, inUse, note, o.asJSON)
}

// printBackends writes the list. The project's own backend is marked rather
// than moved, so the two names always print in the same order and a reader
// (or a --json caller) comparing two projects sees the same table twice.
func printBackends(w io.Writer, project, inUse, note string, asJSON bool) error {
	if asJSON {
		doc := backendsListDoc{Project: project, Backend: inUse, Complete: note == "", Note: note}
		for _, n := range selectableBackends {
			doc.Backends = append(doc.Backends, backendsEntry{Name: n, InUse: n == inUse})
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	for _, n := range selectableBackends {
		line := pluginwire.Printable(n)
		if n == inUse {
			line += "\t" + pluginwire.Printable(project) + "'s backend"
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}
