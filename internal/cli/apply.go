package cli

// apply.go is `fugaro apply` (docs/composite-commands, AP3): the one command
// that runs the follow-up steps the management commands saved for later.
//
// A management command writes its change and then runs the steps that make the
// change live — publishing the project policy, redeploying the checkout's
// repository, building a catalog image — and `--no-apply` is the one word that
// saves the change and stops (D1565). What the flag leaves behind is a local
// record of the steps owed (internal/apply, AP1) and this command is what reads
// it and runs it (D1560, D1562).
//
// The steps are the initflow stages, run as a named subset through the same
// loop every door uses (stagesNamed, AP2), plus the one step that is not a
// stage: the billable catalog image build (D1577). The record is a hint and
// never authority (D1575) — every step checks the state first and does nothing
// when there is nothing to do — so a record that is stale, queued twice or
// carried here from another installation can waste a step's time but never its
// outcome.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// applyName is the word this command is, in both places it is named: the log a
// run is filed under (D1351) and the door the loop prints its lines for. The
// two are the same string because the name a person types is the name every
// line has to use (D1560).
const applyName = "apply"

// applyLong is the command's help: what it runs, in what order, and what a
// step that fails leaves behind.
const applyLong = `Run the follow-up steps a management change saved for later.

A management command (settings set, image add, models rm, workspace add, ...)
writes its change and then runs the steps that make it live: publishing the
project policy, redeploying the checkout's repository, building a catalog
image. A step its own run did not finish stays owed, and this command runs
what is owed.

Every owed step runs once, in the installation's own order, whatever queued it
and however many changes asked for the same one. Each step checks the state
first and does nothing when there is nothing to do, so running this command
again costs nothing. A step that fails leaves its change saved and the step
owed: this command says so and exits non-zero, and running it again finishes
the job.

A published list of who has access, such as terraform.budget_admins, is taken
before the first step where only it changed. Where yours changed too, nothing
runs until you pick a side: a bare --ours or --theirs takes the published list,
and --ours=KEY keeps yours.

With --status it prints what is owed and changes nothing.
`

// applyOptions are the command's flags.
type applyOptions struct {
	// status is --status: print what is owed and run nothing. It writes
	// nothing either, which is what makes it the one read the console is
	// admitted to (D1569).
	status  bool
	asJSON  bool
	config  string
	project string
	// chain says this run is a management command's own follow-up rather than
	// `fugaro apply` (AP6). The steps it runs are the ones the command's own
	// change owes, and the rule that decides whether one is answered is the
	// chain's (chainAnswered) rather than the record reader's (applyAnswered).
	chain bool
	merge mergeFlags
}

func newApplyCmd() *cobra.Command {
	var o applyOptions
	cmd := &cobra.Command{
		Use:   "apply [--status]",
		Short: "Run the follow-up steps a management command saved for later",
		Long:  applyLong,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runApply(cmd, o)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.status, "status", false, "print the steps that are owed and change nothing")
	f.BoolVar(&o.asJSON, "json", false, "print the answer as a JSON document")
	f.StringVar(&o.config, "config", "", "the project config file to use (default: the project's own under $XDG_CONFIG_HOME/fugaro/projects)")
	f.StringVar(&o.project, "project", "", "the Fugaro project to act on (default: the checkout's fugaro.yaml project:, else $FUGARO_PROJECT, else the only project config)")
	addMergeFlags(cmd, &o.merge)
	return cmd
}

// addNoApplyFlag registers --no-apply on cmd and answers whether it was passed.
//
// One helper rather than a flag each command spells for itself (D1565): every
// management command writes its change and then runs the steps that make it
// live, and the flag has to be the same word, the same help line and the same
// behaviour everywhere — two spellings of "save this and stop" are two
// behaviours the day one of them is changed. `fugaro apply` runs what it leaves
// behind, and nothing else does.
func addNoApplyFlag(cmd *cobra.Command) *bool {
	return cmd.Flags().Bool("no-apply", false,
		"save the change and run none of its follow-up steps: fugaro apply runs them later")
}

// applyStatusVersion is the version of this command's JSON document. The
// console reads `fugaro apply --status --json` through the fence (D1569), so
// the shape is a contract: a field is added and never repointed, and the
// document carries the version it was written as (F9,
// schemas/apply-status.schema.json).
const applyStatusVersion = 1

// applyDoc is the JSON answer of every arm of this command: what is owed, and —
// for a run — what it ran.
type applyDoc struct {
	Version int `json:"version"`
	// Project and GCPProject are the installation this answer is about, and
	// they are the pair every entry of the record is bound to (D1575).
	Project    string `json:"project"`
	GCPProject string `json:"gcp_project"`
	// Recorded says whether a record of what is owed is on disk at all. A
	// machine that never made a change and one whose record was deleted read
	// the same — nothing is owed — and this is what tells the two apart in the
	// answer (D1575).
	Recorded bool `json:"recorded"`
	// Current says whether the record was stamped against the project config as
	// it stands. False means the config changed since the last apply, so what
	// the record owes may be older than the config, or newer than it.
	Current bool `json:"current"`
	// Pending is what is still owed, in the order it runs, and it is written
	// even when it is empty: `[]` is "nothing is owed", which is a different
	// answer from a document that could not be read.
	Pending []applyRow `json:"pending"`
	// Applied is the steps a run answered, in the order they ran. It is absent
	// for --status, which runs none, and never present-and-empty for a run: a
	// run that answered nothing has nothing to report as applied.
	Applied []string `json:"applied,omitempty"`
	// Unpublished names the config documents ("layer", "project") that hold
	// changes not yet published; UnpublishedUnread is why the bucket could not
	// be asked. Both are absent when nothing is to say.
	Unpublished       []string `json:"unpublished,omitempty"`
	UnpublishedUnread string   `json:"unpublished_unread,omitempty"`
}

// applyUnpublished is what `apply` says of config not yet published. It reads
// the bucket once and publishes nothing; a machine whose storage is a fake has
// nothing published to compare against, so it says nothing.
type applyUnpublished struct {
	names      []string
	executable bool
	unread     string
}

func readUnpublished(ctx context.Context, lc *localcfg.Config) applyUnpublished {
	if fakeEndpointsOnGS(lc, lc.BucketURL()) {
		return applyUnpublished{}
	}
	names, exe, err := unpublishedDocs(ctx, lc)
	if err != nil {
		return applyUnpublished{unread: oneLineCLI(err.Error())}
	}
	return applyUnpublished{names: names, executable: exe}
}

func (u applyUnpublished) print(w io.Writer) {
	switch {
	case u.unread != "":
		fmt.Fprintf(w, "Could not check for unpublished config: %s\n", safetext.Field(u.unread))
	case len(u.names) > 0:
		docs := make([]string, len(u.names))
		for i, n := range u.names {
			docs[i] = n
			if n == docProject {
				docs[i] = "project file"
			}
		}
		verb, flag := "has", ""
		if len(docs) > 1 {
			verb = "have"
		}
		if u.executable {
			flag = " --executable-changes"
		}
		fmt.Fprintf(w, "The %s %s unpublished changes: fugaro config publish%s\n", strings.Join(docs, " and the "), verb, flag)
	}
}

// applyRow is one owed step as the document holds it: the step, and the change
// that asked for it. It is the change's subject only and never a value (D1570).
type applyRow struct {
	Step string `json:"step"`
	Kind string `json:"kind"`
	Key  string `json:"key"`
}

func runApply(cmd *cobra.Command, o applyOptions) error {
	selection := settingsAimedSelection
	if o.status {
		selection = settingsReadSelection
	}
	sel, lc, err := selection(settingsWriteOptions{config: o.config, project: o.project})
	if err != nil {
		return err
	}
	if o.status {
		pending, recorded, err := loadPendingSteps(lc)
		if err != nil {
			return err
		}
		return printApplyStatus(cmd, lc, pending, recorded, applyCurrent(pending, recorded, sel.Path), o.asJSON)
	}
	// The run reads the record itself, and only once it holds the workdirs
	// lock: reading it here would be reading a copy a run that may take minutes
	// would then write back whole (applyRunSteps).
	return applyRunSteps(cmd, lc, sel.Path, o)
}

// applyRecordRead is where a run reads the record, and it is a variable for one
// reason: a run reads the record twice on purpose (applyRunSteps), and the fact
// the second read exists for — a change that landed while the run was going —
// is one no test can otherwise make happen between the two.
var applyRecordRead = loadPendingSteps

// loadPendingSteps reads what this machine owes for lc's project, and answers
// whether a record is on disk at all.
//
// A machine that never made a change and one whose record was deleted are the
// same read (LoadPending answers an empty document and no error for a missing
// file, D1575), and the two are told apart by what the answer says rather than
// by a second store: the record is a hint, and what says whether anything was
// owed is the stamp beside it.
func loadPendingSteps(lc *localcfg.Config) (*apply.Pending, bool, error) {
	path, err := apply.PendingPath(os.Getenv, lc.Name)
	if err != nil {
		return nil, false, userErr("%v", err)
	}
	_, statErr := os.Stat(path)
	recorded := statErr == nil
	p, err := apply.LoadPending(os.Getenv, lc.Name, lc.GCPProject)
	if err != nil {
		// A record bound to another project or another installation is refused
		// here rather than run: its steps would be run against an installation
		// the change was never made for (D1575).
		return nil, recorded, userErr("%v", err)
	}
	return p, recorded, nil
}

// applyCurrent reports whether the record was stamped against the project
// config as it stands now (D1575).
func applyCurrent(p *apply.Pending, recorded bool, path string) bool {
	return recorded && p.LastApply != "" && p.LastApply == applyConfigStamp(path)
}

// applyConfigStamp is the stamp Pending.LastApply holds: the hash of the local
// project config's bytes at the last apply that finished. A project selected
// without a file of its own has no bytes to stamp and answers "", which is no
// stamp rather than a stamp of nothing.
func applyConfigStamp(path string) string {
	if path == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// applyRunSteps is the command's run: the owed steps, each once, in the order
// the record gives them.
//
// The record is read once the workdirs lock is held and settled against the one
// on disk when the run ends, never against a copy read before either. A run is
// minutes of Terraform, and a record read early and written back whole would
// drop a step another command queued while it was going — the change would read
// as applied, and never be published (D1563). Two reads are what keep that
// apart: the first says what to run, and the second, after the run, holds
// whatever was queued meanwhile, of which only the entries still identical to
// the ones read are cleared (apply.ClearUnchanged).
func applyRunSteps(cmd *cobra.Command, lc *localcfg.Config, path string, o applyOptions) error {
	// Only a run that will take the lease is refused here, as lockApply
	// decides; a publish-only run reaches no cloud write beyond the record's.
	if p, _, err := loadPendingSteps(lc); err != nil || stepsNeedLease(p.Names()) {
		if err := refuseHostileEnv(lc); err != nil {
			return err
		}
	}
	// D1541's fence, called here because this door reaches no cloud client of
	// its own: it starts the init engine straight away, so the run that would
	// write into the project is the one that has to refuse it. It stands before
	// the record is read, not after, so an unmanaged project is refused whether
	// or not something happens to be owed — what this command is for is running
	// steps that write, and the record is a hint about which ones rather than
	// the reason it may act. `fugaro apply --status`, the read, returns in
	// runApply before this and is not fenced.
	if err := requireManaged(cmd.Context(), cmd, lc); err != nil {
		return err
	}
	resolve, err := o.merge.resolution()
	if err != nil {
		return userErr("%v", err)
	}
	ctx, err := o.merge.context(cmd.Context())
	if err != nil {
		return err
	}
	cmd.SetContext(ctx)
	io := &initOptions{door: applyName, yes: true, nonInteractive: true, asJSON: o.asJSON, layerMerge: resolve}
	r := newInitRun(cmd, io)
	r.setProject(lc)
	// The workdirs are the converge's, whichever door converged them, and the
	// redeploy is one of the stages that takes them: this door takes the lock
	// too, where the project is known and before the loop prepares anything.
	// Read first and judged below: the lease is taken only for a record with a
	// step off R14's list, and a run that owes nothing takes none.
	unlock, err := r.lockApply(cmd.Context(), lc)
	if err != nil {
		return err
	}
	defer unlock()
	// Read here and not before the lock: what this run settles is the record as
	// it stands while this command is the machine's writer of it. It is read
	// before the reporter below as well: a run that owes nothing runs no step,
	// and it is a read, not a run — one that files no log (ReportBorrowed).
	pending, recorded, err := applyRecordRead(lc)
	if err != nil {
		return err
	}
	// The door judged the lease from its own read; this is the run's, and a
	// step that landed between the two reads is owed under the lease too. The
	// workdir lock's release gives it back.
	if stepsNeedLease(pending.Names()) {
		if err := r.holdUpdateLease(cmd.Context(), lc); err != nil {
			return err
		}
	}
	if len(pending.Names()) == 0 {
		return applyNothing(cmd, lc, path, pending, recorded, o)
	}
	settled, err := settlePublishedAccess(cmd.Context(), lc, path, resolve, cmd.ErrOrStderr())
	if err != nil {
		return fmt.Errorf("nothing was applied: %w", err)
	}
	if settled != lc {
		lc = settled
		r.setProject(lc)
	}
	// The run's account is the reporter's, filed under this command's name
	// (D1351, D1354): the steps it runs are the loop's, and a command that ran
	// a converge without a reporter of its own would print a second account of
	// the same run beside the one the census expects. The name is written here
	// and not built in the runner below, because the reporter's census
	// (report_exempt.go) reads the name off this call site, and a door whose
	// name is built at run time is an entry it cannot hold.
	run := stepRunFor(cmd, "apply", cmd.ErrOrStderr())
	defer run.close()
	return applyRunRecord(cmd, r, run, lc, path, pending, recorded, pending.Names(), o)
}

// settlePublishedAccess writes the published access lists into this machine's
// config and returns the config to run: a list only the bucket changed, and under
// a bare --ours or --theirs one changed on both sides, which else stops the run.
// It runs before the first step, because the Terraform and policy steps read the
// lists too. own is the lists the calling command has just changed: the published
// one never replaces those.
func settlePublishedAccess(ctx context.Context, lc *localcfg.Config, path string, resolve configmerge.Resolution, out io.Writer, own ...[]string) (*localcfg.Config, error) {
	// An agent's run already holds the published view, and writes no config.
	if path == "" || fakeEndpointsOnGS(lc, lc.BucketURL()) || agentMarker(os.Getenv, stdinIsTerminal(os.Stdin)) != "" {
		return lc, nil
	}
	s, err := cfgSessionFor(ctx, lc)
	if err != nil {
		return nil, accessReadErr(err)
	}
	defer s.b.Close()
	d := s.project
	if d == nil {
		return lc, nil
	}
	if err := s.read(ctx, d); err != nil {
		return nil, accessReadErr(err)
	}
	if !d.exists || d.gen == 0 {
		return lc, nil
	}
	if err := s.check(d, d.theirs); err != nil {
		return nil, err
	}
	base, known, err := s.base(ctx, d)
	if err != nil {
		return nil, accessReadErr(err)
	}
	if !known {
		base = []byte("{}\n")
		if resolve.All == "" && d.baseGen == "" {
			resolve.All = configmerge.SideTheirs // as the first publish settles it (R7)
		}
	}
	ours, err := s.workingCopy(d, base)
	if err != nil {
		return nil, err
	}
	if topKeyTexts(ours)["version"] != strconv.Itoa(localcfg.ConfigVersion) {
		// Version 1 spells the admins' list terraform.operators.
		cur, err := localcfg.ParseJoined(ours)
		if err != nil {
			return nil, userErr("%v", err)
		}
		full, err := cur.Marshal()
		if err != nil {
			return nil, err
		}
		if ours, err = projectHalf(full); err != nil {
			return nil, err
		}
	}
	theirs := currentProject(d.theirs)
	for _, key := range own {
		t, name := accessList(theirs, key), strings.Join(key, ".")
		switch {
		case configmerge.NodeEqual(t, accessList(ours, key)) || configmerge.NodeEqual(t, accessList(base, key)):
		case d.baseGen == "": // a publish with no generation would drop this machine's list
			return nil, userErr("published %s differs; to keep yours: fugaro config pull --ours=%s, then fugaro apply", name, name)
		default: // a bare --ours would take the published list
			return nil, userErr("published %s changed too; to keep yours: fugaro apply --ours=%s", name, name)
		}
	}
	var took bytes.Buffer
	next, err := withPublishedAccess(base, ours, theirs, resolve, true, &took)
	if err != nil {
		return nil, userErr("%s", pluginwire.Printable(oneLineCLI(err.Error())))
	}
	if bytes.Equal(next, ours) {
		return lc, nil
	}
	if hasAnchorsOrTags(ours) {
		return nil, userErr("the published access lists differ, and %s uses YAML anchors or tags; write the values out, then run fugaro apply", path)
	}
	if _, cut, _ := withoutBuildAccount(next); cut {
		return nil, userErr("build.service_account is retired; run fugaro config pull to clear it, then fugaro apply")
	}
	if err := checkProjectDocument(next, s.anchor); err != nil {
		return nil, userErr("the merged project config is invalid: %s", pluginwire.Printable(oneLineCLI(err.Error())))
	}
	// The lists are recorded in the project's own file, so a run over another
	// would keep the old ones.
	file, fileErr := os.Stat(policyConfigPath(lc))
	if run, err := os.Stat(path); fileErr != nil || err != nil || !os.SameFile(file, run) {
		return nil, userErr("the published access lists differ, and --config names another file; run fugaro apply without --config")
	}
	_, _ = took.WriteTo(out)
	// Generation 0: the base stays, as this machine's other changes are not published yet.
	if err := recordProjectConfig(lc, ours, next, 0, out); err != nil {
		return nil, err
	}
	fresh, err := localcfg.Load(path)
	if err != nil {
		return nil, userErr("%s does not read back after the published access lists were written: %v", path, err)
	}
	return fresh, nil
}

// accessReadErr is a failed read of the published lists in one line: the cause
// and the commands that find it and finish the job.
func accessReadErr(err error) error {
	code, why := ExitCode(err), "no access to the runs bucket"
	if !isAccessDenied(err) {
		if code != ExitRemoteError {
			return err // it names its own fix
		}
		cause := err
		for e := err; e != nil; e = errors.Unwrap(e) {
			cause = e
		}
		why = clipped(cause.Error(), 40)
	}
	return &ExitError{Code: code, Err: fmt.Errorf("cannot read the published access lists (%s): run fugaro doctor, then fugaro apply", why)}
}

// settleAccess is apply's rule (settlePublishedAccess) for a door that runs its
// own steps: lc takes the lists in place, and the answer is the file's bytes, old
// where nothing was taken. The layer's steps read no access list, so a run of
// those alone is never stopped for one.
func (r *initRun) settleAccess(ctx context.Context, lc *localcfg.Config, path string, old []byte, names []string) ([]byte, error) {
	if !slices.ContainsFunc(names, func(n string) bool { return n != initflow.Layer }) {
		return old, nil
	}
	var own [][]string
	if r.o.wroteOver != nil && r.o.wrote != nil {
		for _, key := range accessKeys {
			if !configmerge.NodeEqual(accessList(r.o.wroteOver, key), accessList(r.o.wrote, key)) {
				own = append(own, key)
			}
		}
	}
	from := *lc
	var resolve configmerge.Resolution
	if r.o.doorName() == updateDoor.name {
		from.Build.ServiceAccount = "" // update clears it, and it would stop the take
		if rosterDecides(lc) {
			// A clash the pin let pass: the roster has the last word.
			resolve.Keys = map[string]configmerge.Side{rosterKeys[0]: configmerge.SideTheirs, rosterKeys[1]: configmerge.SideTheirs}
		}
	}
	fresh, err := settlePublishedAccess(ctx, &from, path, resolve, r.w, own...)
	if err != nil || fresh == &from {
		return old, err
	}
	var keys []string
	for _, key := range accessKeys {
		keys = append(keys, key[0])
	}
	lc.TakeProjectKeys(fresh, keys)
	return localcfg.ReadConfigFile(path)
}

// notLive is a stop after the change was saved.
func notLive(err error) error { return fmt.Errorf("saved, not live yet: %w", err) }

// applyRunRecord is the run itself: names, each once, in the order the record
// gives them, settled against the record on disk when the run ends. It is the
// one runner of a step — `fugaro apply` names every entry the record owes, and
// a management command names the steps its own change owes (chainApply) — so
// the order, the check-first rule, the clearing and the sentence a step left
// owed are one code path and not two that can come to disagree.
//
// r is the run the caller opened, with the workdirs lock already held: the lock
// is the caller's, because what a run reads before the lock is the caller's own
// question (a command that owes nothing runs no step, and `fugaro apply` reads
// the record for that answer). run is the reporter the caller opened for it,
// under its own door's name, and the caller is the one that closes it: the
// name a log is filed under is a literal at that door's call site and never a
// string this runner builds (report_exempt.go's census reads it there).
func applyRunRecord(cmd *cobra.Command, r *initRun, run *stepRun, lc *localcfg.Config, path string, pending *apply.Pending, recorded bool, names []string, o applyOptions) error {
	io := r.o
	// The reporter is this command's: the steps print one line each through it,
	// and the closing line is printed where this command's own run ends
	// (ReportBorrowed below). A converge invoked here with a reporter of its
	// own would file a log this command never names.
	r.rep, r.repLog = run.rep, run.log
	r.settlePublishedCatalog(context.Background(), lc)
	r.readBatchOptIn(cmd.Context(), lc)
	spec, err := installOptions(io, lc)
	if err != nil {
		return err
	}
	old, _ := localcfg.ReadConfigFile(path)
	e := &initEngine{r: r, lc: lc, spec: spec, path: path, old: old}
	// The run's own cover, for the gate: this door builds no review (a chain
	// asks nothing), so the plan of a step it runs is judged by the cover the
	// review would have printed rather than by a step that had none
	// (init_review.go's coverOf).
	r.cover = e.cover
	// The managed project's read, once for the whole run, and before the first
	// step: a chain's steps are the same stages under the same gate
	// (gateable), so a managed project's owner and a coding agent's session
	// reach them exactly as `fugaro update` does, and each step that writes is
	// recorded (D1014, D1545). A project that is not managed keeps every
	// refusal it has, which is what the steps below answer with.
	if err := e.gateRun(cmd.Context()); err != nil {
		return err
	}

	var ran, kept []string
	// A stage that prints to cmd.OutOrStdout() directly — the policy stage's
	// publish diff is the loudest — would land on the stdout this command's
	// answer is on, and --json answers one document and no line of anything else
	// (G2). So the command is pointed at stderr for the length of the run and
	// its own writer goes on the answer. The catalog build below runs inside
	// that same window: whatever it writes where the command's output is — the
	// notice its no-catalog arm answers with, a step line — is not the answer.
	answer := cmd.OutOrStdout()
	cmd.SetOut(cmd.ErrOrStderr())
	stageNames := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == apply.CatalogBuild || n == apply.ConfigMirror })
	states := map[string]initflow.StageResult{}
	var unanswered []string
	var res *initflow.Result
	var runErr error
	runNamed := func(names []string) {
		stages, un := stagesNamed(e, names...)
		unanswered = append(unanswered, un...)
		opts := e.options()
		opts.ReportBorrowed = true
		res, runErr = e.r.runStages(cmd.Context(), stages, opts)
		if res != nil {
			for _, st := range res.Stages {
				states[st.Name] = st
			}
		}
	}
	// The catalog image is the one step that is not a stage (D1577), and it
	// runs between two halves of the rest, as apply.Order lists them: after the
	// publish, because the credentials service clones an entry's repository only
	// for the published catalog (#7098), and before the redeploy that pins its
	// digest. A publish that fails stops the build, which could only be refused.
	// A build that fails leaves the entry published and every step owed, so
	// running this command again finishes the whole job: until then a job keeps
	// the image it has, as after a build `fugaro update` could not finish.
	building, stopped := slices.Contains(names, apply.CatalogBuild), false
	if building && slices.Contains(stageNames, initflow.Policy) {
		runNamed([]string{initflow.Policy})
		stopped = runErr != nil || res.Failed != nil || len(res.Left) > 0
	}
	switch {
	case stopped:
		// Only what was reached is named; the record keeps every step owed.
		stageNames = []string{initflow.Policy}
	case building:
		if err := applyCatalogBuild(cmd, lc, run); err != nil {
			// --json answers one document on every outcome (G2), and this arm
			// returns ahead of the answer below: the document is the record as
			// it was read, with every step still owed. It goes
			// on the answer, which the redirect above is not pointed at.
			if o.asJSON {
				fmt.Fprintln(answer, string(applyDocJSON(lc, pending, recorded, applyCurrent(pending, recorded, path), nil, applyUnpublished{})))
			} else {
				applyKeptLine(answer, []string{apply.CatalogBuild})
			}
			return err
		}
		ran = append(ran, apply.CatalogBuild)
	}
	if !stopped {
		runNamed(slices.DeleteFunc(slices.Clone(stageNames), func(n string) bool { _, done := states[n]; return done }))
	}
	cmd.SetOut(answer)
	// The mirror is a step of its own, after the stages that publish what it
	// mirrors; one that is not done stays owed and fails nothing.
	if slices.Contains(names, apply.ConfigMirror) {
		if applyConfigMirror(cmd.Context(), cmd.ErrOrStderr(), lc) {
			ran = append(ran, apply.ConfigMirror)
		} else {
			kept = append(kept, apply.ConfigMirror)
		}
	}

	for _, n := range stageNames {
		if slices.Contains(unanswered, n) {
			// A name this door registers no stage under — the services slot,
			// the Batch backend's compute on an installation that has not opted
			// in (where it has, the stage is registered: updatesComputeRoot),
			// the project stage, or a name that is no stage at all. It stays
			// owed rather than being dropped: a run that quietly did fewer
			// steps than it was asked for is the one thing neither the record
			// nor this command may do.
			kept = append(kept, n)
			continue
		}
		if applyStepAnswered(n, states[n], o) {
			ran = append(ran, n)
			continue
		}
		kept = append(kept, n)
	}
	if stopped {
		kept = append(kept, apply.CatalogBuild)
	}
	ran = apply.Order(ran)

	policyWarned := states[initflow.Policy].Warned

	// The record is written before the answer, and it is written from the one on
	// disk now rather than the copy read above: the steps this run answered are
	// cleared where they are still the entries that were read, so a step queued
	// while the run was going stays owed (D1563) — and the stamp is written only
	// when nothing at all is left, so a change queued meanwhile never reads as
	// applied to it (D1575). A run that answered everything stamps the config as
	// it stands now — a stage may have written it — so the next read can tell a
	// config that changed since from one that did not. A machine that had no
	// record and answered nothing is not given one: nothing was ever owed here,
	// and a write would be this command inventing state.
	after, afterRecorded, err := applyRecordRead(lc)
	if err != nil {
		return userErr("%v", err)
	}
	after.ClearUnchanged(pending, ran...)
	if len(kept) == 0 && runErr == nil && len(after.Steps) == 0 {
		after.LastApply = applyConfigStamp(path)
	}
	wrote := afterRecorded || len(ran) > 0
	if wrote {
		if err := apply.SavePending(os.Getenv, lc.Name, after); err != nil {
			return userErr("%v", err)
		}
	}
	current := applyCurrent(after, wrote, path)

	switch {
	case o.asJSON:
		fmt.Fprintln(cmd.OutOrStdout(), string(applyDocJSON(lc, after, wrote, current, ran, readUnpublished(cmd.Context(), lc))))
	case len(kept) > 0:
		applyKeptLineFor(cmd.OutOrStdout(), kept, policyWarned)
	case o.chain:
		// A chain says nothing of its own when its steps answered: the command
		// that called has already said what it wrote, and the steps' own lines
		// are the run's account (spec rule 4: no internal word on the answer of
		// a command whose change is live).
	default:
		fmt.Fprintf(cmd.OutOrStdout(), "applied %s\n", strings.Join(ran, ", "))
	}

	switch {
	case runErr != nil:
		return userErr("%v", runErr)
	case res.Failed != nil:
		// The stage's own error, which is a user error or a remote one already:
		// the fix line names the step, and this command adds nothing to it.
		return res.Cause
	case len(res.Left) > 0:
		return userErr("%v", res.Left[0].Text)
	case len(kept) > 0:
		return applyKeptError(kept, policyWarned)
	}
	return nil
}

func applyKeptError(kept []string, policyWarned bool) error {
	if policyWarned && slices.Contains(kept, initflow.Policy) {
		return userErr("%s still owed; %s", strings.Join(kept, ", "), policyKeptNeeds)
	}
	return userErr("%s still owed; run `fugaro apply` again to finish the steps it can answer", strings.Join(kept, ", "))
}

// applyNothing is the answer of a run that owes nothing (D1568): exit 0, the
// sanctioned sentence, and — beside it — what this machine can say about the
// record it read (D1575).
func applyNothing(cmd *cobra.Command, lc *localcfg.Config, path string, pending *apply.Pending, recorded bool, o applyOptions) error {
	current := applyCurrent(pending, recorded, path)
	u := readUnpublished(cmd.Context(), lc)
	if o.asJSON {
		fmt.Fprintln(cmd.OutOrStdout(), string(applyDocJSON(lc, pending, recorded, current, nil, u)))
		return nil
	}
	w := cmd.OutOrStdout()
	fmt.Fprintln(w, "Nothing to apply.")
	applyRecordNote(w, recorded, current)
	u.print(w)
	return nil
}

// applyRecordNote is what keeps a missing or stale record from being silent
// (D1575). A machine that owes nothing and a machine whose record was deleted
// read the same — nothing is owed — so the answer says which of the two it can
// tell apart, and neither sentence promises a comparison this build does not
// make: the stamp beside the record (Pending.LastApply) is read here and
// written here, and the command that recomputes what a config still needs
// against it is not built yet.
func applyRecordNote(w io.Writer, recorded, current bool) {
	switch {
	case !recorded:
		fmt.Fprintln(w, "No record of what this machine owes is on disk: nothing is recorded as owed. A record that was deleted leaves the same answer, and what the project config still needs is not recomputed here.")
	case !current:
		fmt.Fprintln(w, "The project config changed since the last apply, and nothing owed is recorded against it.")
	}
}

// policyKeptNeeds is why `fugaro apply` again is no fix for a kept policy
// step: the publish was refused to this caller or needs a person at a terminal.
const policyKeptNeeds = "the policy needs an admin, or `fugaro update` at a terminal"

// applyKeptLine is D1563's sentence: the change is saved, it is not live yet,
// and `fugaro apply` is the command that finishes it. The steps it names are
// the ones this run could not answer, and the run's own account above says why.
//
// A kept redeploy says where to run it: the repository stage's Terraform root
// is per repository (D1574), so a machine with no checkout of the repository
// the change was made for cannot run that step, and the answer has to say so
// rather than send the person to the same machine again.
//
// A kept workspace-project says where too, for a reason of this command's own:
// its step is a grant confirmed by a typed name, and no run of `fugaro apply`
// can give that word, so the command it names is `fugaro update`.
//
// The names are the record's and not this command's: it is a file in the
// machine's own config directory, nothing fences it, and the reader checks the
// entry's binding and never its name (D1575) — so a name this build registers
// no stage for is kept, and a name can carry an escape sequence that would
// redraw the very line saying the change is not live yet. Each one is escaped
// where it is joined, the way the status table escapes the same names.
//
// That same reading is why the sentence every other kept step gets promises the
// steps this command can answer rather than the job: the entries above are the
// two that have a better command to name, and the rest of them are not all steps
// a second run finishes. A name this door registers no stage under — the
// workspace's own project, its services slot, the Batch backend's compute — is
// kept however often the command runs, and a stage that skipped without doing its
// work stays owed until what it wanted is there. "Finish the job" is a sentence
// those entries cannot keep, and the machine it sends the reader back to answers
// with the same line and no more work done.
func applyKeptLine(w io.Writer, kept []string) { applyKeptLineFor(w, kept, false) }

// applyKeptLineFor takes whether the policy stage warned: only a cut publish
// needs an admin; a merely owed policy step is one `fugaro apply` finishes.
func applyKeptLineFor(w io.Writer, kept []string, policyWarned bool) {
	names := make([]string, 0, len(kept))
	for _, n := range kept {
		names = append(names, safetext.Field(n))
	}
	fmt.Fprintf(w, "saved, not live yet: %s still owed\n", strings.Join(names, ", "))
	if slices.Contains(kept, initflow.Repository) {
		fmt.Fprintln(w, "Run `fugaro apply` in a checkout of the repository the change was made for: the redeploy is that repository's own Terraform root, and this machine has none of it.")
		return
	}
	// A kept workspace-project is not a step this command can ever answer: it
	// is an access grant, the owner's own at their terminal (workspace_create.go),
	// and apply runs with no terminal of its own, so "run `fugaro apply` again"
	// would promise a second run that reaches the same wall.
	if slices.Contains(kept, initflow.WorkspaceProject) {
		fmt.Fprintln(w, "Run `fugaro update` in your own terminal window, not through a coding agent or a pipe: this step grants access and is the owner's.")
		return
	}
	if policyWarned && slices.Contains(kept, initflow.Policy) {
		fmt.Fprintln(w, "The policy is saved, not live: it needs an admin, or `fugaro update` at a terminal.")
		return
	}
	fmt.Fprintln(w, "Run `fugaro apply` again to finish the steps it can answer: every step checks the state first, so the ones that already ran cost nothing.")
}

// applyAnswered reports whether a stage's own answer means the step it was run
// for is done: Changed and Done are the stage having done the work, and Skipped
// is it having found nothing to do — the read-only check first, which is the
// rule every step obeys (D1575).
//
// A skip is the one answer of the three that is not always an answer: the layer
// stage skips when the bucket it would publish into cannot be read, and the
// policy stage when the node it migrates is held or is another installation's,
// and neither published anything. Those carry Undone and leave the step owed
// (D1567: what `update` clears is the steps of the stages it ran successfully;
// D1575: a check that found nothing owed is what answers a step).
//
// Everything else leaves the step owed too: Blocked and WaitingForBilling are a
// stage that never got to its work, NeedsYou is one only the person can finish,
// Failed is the failure D1563 keeps, and Todo is a stage the loop did not reach
// — none of them is an installation that has the change live.
func applyAnswered(st initflow.StageResult) bool {
	switch st.State {
	case initflow.Changed, initflow.Done:
		return true
	case initflow.Skipped:
		return !st.Undone
	}
	return false
}

// answered is the rule of the run at hand: the record reader's or the chain's.
func (o applyOptions) answered(st initflow.StageResult) bool {
	if o.chain {
		return chainAnswered(st)
	}
	return applyAnswered(st)
}

// applyStepAnswered is whether ONE step of a run is answered by the stage that
// ran it: the run's own rule (answered) with the exception that is the step's
// and not the door's.
//
// The redeploy is that exception (D1574): the repository stage's Terraform root
// is per repository and per checkout, so a skip of it says this machine has no
// checkout of the repository the change was made for — the step did not run and
// stays owed, with the sentence that says where to run it, whichever door asked
// for it. Every other step's skip is the run's own rule's to read.
//
// The policy step is the other: a warned policy outcome left the local edit
// unpublished (a caller the roles refuse, no terminal for a widening, or a node
// that moved), so the step stays owed even where the migration was written
// (D1575).
func applyStepAnswered(step string, st initflow.StageResult, o applyOptions) bool {
	if step == initflow.Repository && st.State == initflow.Skipped {
		return false
	}
	if step == initflow.Policy && st.Warned {
		return false
	}
	return o.answered(st)
}

// chainAnswered reports whether a stage's own answer means the step a
// management command's own chain ran it for is done (AP6).
//
// It is applyAnswered's rule with one difference, and the difference is what
// the two doors are. `fugaro apply` settles a record a command wrote earlier —
// possibly in another terminal, possibly for another installation, possibly
// for a change this run never saw — so it clears a step only where the stage
// really did the work (D1575: the record is a hint, and a step that cleared
// with nothing published would be a change nothing remembers is not live). A
// chain is the command that made the change answering for it here and now: it
// is the same process, the same installation and the same config file, and
// spec rule 1 asks it to finish with the change live and nothing pending.
//
// A stage that skipped without doing its work is therefore an answer to a
// chain, and it is the answer the after-write hook already gives the same
// stage in the same state (write_publish.go: a run that failed or left
// something for the person is "saved and not live yet", and a skip is
// neither). The skips in question are the ones that say the thing the step
// would publish does not exist here at all — a project whose config names no
// database, so there is no published node to read, and a database the
// ownership pair does not prove is ours, so there is nothing to migrate here —
// and a step left owed for them is a command that can never finish on such a
// project, with `fugaro apply` sent to a wall it cannot pass either.
//
// What it does not answer is a stage that stopped short with work to do: those
// leave the run on an error or on a line for the person (a failed plan, a node
// held where it is, a first publish only the owner's terminal may confirm), and
// this rule reads them exactly as applyAnswered does. The redeploy is kept owed
// before either rule is asked, because a checkout this machine does not have is
// not an answer (D1574, applyRunRecord).
func chainAnswered(st initflow.StageResult) bool {
	switch st.State {
	case initflow.Changed, initflow.Done, initflow.Skipped:
		return true
	}
	return false
}

// applyCatalogBuild runs the one pending step that is not a stage: the billable
// Cloud Build of a catalog image (apply.CatalogBuild, D1577).
//
// Its check comes first, as every step's does (D1575): the entry was written
// into this machine's own config by the command that queued the step, and a
// config that names no catalog image this installation builds owes nothing, so
// this reads nothing and builds nothing.
//
// What is left is the build command's own path, which is where every rule
// already is: it leases the build from the job budget and refuses without a
// lease (D1543), so a change saved with --no-apply is never a billable build
// nobody asked for (F6); and a coding agent's session is admitted to it exactly
// as it is to `fugaro image build` (AG5c, D3425) — the run's own gate read
// (gateRun) is what the session answers to, and each entry the build reaches is
// judged on its own (image_build_managed.go's admitEntry), which is where the
// refusal a session with no admission belongs.
func applyCatalogBuild(cmd *cobra.Command, lc *localcfg.Config, run *stepRun) error {
	if !infra.CatalogBuilds(lc) {
		return nil
	}
	// The build acts on the installation this command was aimed at, and it is
	// handed that installation rather than being left to select one: this
	// command's own selection is checkout-blind (settingsAimedSelection), while
	// a build that selected for itself reads the working directory's checkout
	// before anything else (selectProject) — so a build left to itself in a
	// checkout of another project would build THAT project's catalog, lease the
	// Cloud Build against that installation's budget, and answer nothing to
	// this run's record: the aimed project's step would clear as applied with
	// its catalog unbuilt (D1577). Passing the config on is also what keeps the
	// build out of the checkout rule that refuses a command whose project and
	// checkout disagree, which is a fact about this command's aim and not about
	// the repository the Dockerfile is read out of.
	//
	// It runs inside this command's own run as well (D1354): the build's
	// steps and their output are this run's account and this run's one log, not
	// a second `image-build` log filed beside it.
	return runImageBuildFromCatalog(cmd, "", imageBuildOptions{lc: lc, run: run})
}

// clearAnsweredSteps is D1567: `update` runs every stage, so the stages it ran
// successfully are steps nothing owes any more, and their entries are cleared.
//
// It is the update door's alone. `setup` converges the same stages, but the
// record is settled by the command whose job is to bring an installation up to
// date, and a second door clearing a record it did not write is a record nobody
// can date.
//
// What it may not do is fail the run. The record is a hint (D1575) and `update`
// is the one command that has to work (CLAUDE.md): a record this build cannot
// read — one bound to another installation, one from a newer fugaro, one that
// is not JSON — and a write that does not land are both said and carried past,
// because the step they leave owed is one `fugaro apply` runs again for nothing
// (every step checks the state first). A stage that failed, one that was
// blocked behind one that did not finish, one that left something for the
// person, one that skipped without doing its own work (applyAnswered's Undone)
// and the redeploy of a repository with no checkout here all keep their steps
// owed, and a catalog build is never touched: `update` does not run it
// (D1577).
//
// The stamp beside the entries is not this command's to write: it dates the
// last `fugaro apply` that finished (D1575), and an update that stamped it
// would say a config was applied when what was owed for it may not have been.
func (e *initEngine) clearAnsweredSteps(res *initflow.Result) {
	if e.r.o.door != updateDoor.name || res == nil || e.lc == nil || e.lc.Name == "" {
		return
	}
	// What is dropped is the entry the run READ, and nothing else: an update is
	// minutes of Terraform and the record is a file another terminal writes —
	// a management command run with --no-apply, for a change this run's own
	// stage has already gone past. Clearing by name would drop that change
	// unrun while the record read as settled, which is what ClearUnchanged
	// exists for, and it is the shape the apply side settles with
	// (applyRunSteps). Nothing read before the first stage is nothing cleared:
	// an unread record is not a licence to drop entries.
	if e.owedBefore == nil {
		if e.owedBeforeErr != nil {
			fmt.Fprintf(e.r.notes(), "fugaro: warning: the steps saved for later were not read, so none were cleared: %v\n", e.owedBeforeErr)
		}
		return
	}
	var cleared []string
	for _, st := range res.Stages {
		if applyStepAnswered(st.Name, st, applyOptions{}) {
			cleared = append(cleared, st.Name)
		}
	}
	if len(cleared) == 0 {
		return
	}
	pending, _, err := applyRecordRead(e.lc)
	if err != nil {
		fmt.Fprintf(e.r.notes(), "fugaro: warning: the steps saved for later were not read, so none were cleared: %v\n", err)
		return
	}
	if len(pending.Steps) == 0 {
		return
	}
	pending.ClearUnchanged(e.owedBefore, cleared...)
	if err := apply.SavePending(os.Getenv, e.lc.Name, pending); err != nil {
		fmt.Fprintf(e.r.notes(), "fugaro: warning: %s still recorded as owed: %v\n", strings.Join(cleared, ", "), err)
	}
}

// readOwedBefore reads the record as this door finds it, before the first stage
// plans: clearAnsweredSteps drops at the end only the entries still identical
// to these, so a step another terminal queued — or one a stage re-queued after
// failing — while the run was going stays owed, and a change nothing published
// is never recorded as settled (D1563).
//
// It is the update door's alone, which is the door that clears, and a read that
// fails is no reason to stop: the record is a hint (D1575) and `update` is the
// one command that has to work. The error is kept for clearAnsweredSteps to say,
// because nothing read is nothing cleared — the entries stay owed, which is the
// side the record fails on (`fugaro apply` runs them again for nothing, and
// every step checks the state first).
func (e *initEngine) readOwedBefore() {
	if e.r.o.door != updateDoor.name || e.lc == nil || e.lc.Name == "" {
		return
	}
	pending, _, err := applyRecordRead(e.lc)
	if err != nil {
		e.owedBeforeErr = err
		return
	}
	e.owedBefore = pending
}

// printApplyStatus is `fugaro apply --status`: what is owed, in the order it
// runs, and nothing else. It runs no step and writes no file, which is what
// makes it the one read the console is admitted to (D1569).
func printApplyStatus(cmd *cobra.Command, lc *localcfg.Config, pending *apply.Pending, recorded, current, asJSON bool) error {
	u := readUnpublished(cmd.Context(), lc)
	if asJSON {
		fmt.Fprintln(cmd.OutOrStdout(), string(applyDocJSON(lc, pending, recorded, current, nil, u)))
		return nil
	}
	w := cmd.OutOrStdout()
	if len(pending.Names()) == 0 {
		fmt.Fprintln(w, "Nothing to apply.")
		applyRecordNote(w, recorded, current)
		u.print(w)
		return nil
	}
	rows := applyRows(pending)
	fmt.Fprintf(w, "%s owed for %s (GCP %s):\n", applyCount(len(rows)), lc.Name, lc.GCPProject)
	for _, row := range rows {
		fmt.Fprintf(w, "  %s\t%s\n", safetext.Field(row.Step), applyChangeText(row))
	}
	fmt.Fprintln(w, "Run `fugaro apply` to run them.")
	u.print(w)
	return nil
}

// applyCount is the first line of the status answer: how many steps are owed,
// in words, so the sentence reads for one and for many.
func applyCount(n int) string {
	if n == 1 {
		return "1 step is"
	}
	return fmt.Sprintf("%d steps are", n)
}

// applyChangeText is the change that asked for a step, as the person running
// this command reads it. The key is written by a person — a setting key or a
// resource type — so it goes through safetext: it lands on a terminal, and a
// key that carries an escape sequence would draw whatever it liked there
// (D1575).
func applyChangeText(row applyRow) string {
	key := safetext.Field(row.Key)
	switch apply.Kind(row.Kind) {
	case apply.Setting:
		return "a settings change (" + key + ")"
	case apply.Resource:
		return "a " + key + " change"
	}
	return key
}

// applyRows is what the record owes as the document holds it, in the order the
// steps run.
func applyRows(p *apply.Pending) []applyRow {
	byStep := make(map[string]apply.PendingStep, len(p.Steps))
	for _, s := range p.Steps {
		byStep[s.Step] = s
	}
	rows := make([]applyRow, 0, len(p.Steps))
	for _, n := range p.Names() {
		s := byStep[n]
		rows = append(rows, applyRow{Step: n, Kind: string(s.Change.Kind), Key: s.Change.Key})
	}
	return rows
}

// applyDocJSON is the command's answer as its versioned document.
func applyDocJSON(lc *localcfg.Config, p *apply.Pending, recorded, current bool, applied []string, u applyUnpublished) []byte {
	doc := applyDoc{
		Version:    applyStatusVersion,
		Project:    lc.Name,
		GCPProject: lc.GCPProject,
		Recorded:   recorded,
		Current:    current,
		Pending:    applyRows(p),
		Applied:    applied,

		Unpublished:       u.names,
		UnpublishedUnread: u.unread,
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		// The document is a fixed shape of strings, a bool and a number: a
		// failure here is this program's, and an answer that is not JSON is
		// worse than an empty one a reader can refuse.
		return []byte("{}")
	}
	return b
}

// lockApply takes this door's locks: the workdirs always and the update lease
// only when the record owes a step off the lease-free list (R14). A record that
// cannot be read takes it, the conservative side.
func (r *initRun) lockApply(ctx context.Context, lc *localcfg.Config) (func(), error) {
	p, _, err := loadPendingSteps(lc)
	return r.lockDoor(ctx, lc, err != nil || stepsNeedLease(p.Names()))
}
