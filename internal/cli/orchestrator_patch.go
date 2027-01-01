package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// maxPatchDocumentBytes bounds one patch document. O0 bounds the ops at
// orchestrator.MaxOps, and this bounds the bytes a caller can hand the command
// before the document is even parsed: a megabyte is far past the largest patch
// the format admits and far short of anything a run should read into memory on
// a person's behalf.
const maxPatchDocumentBytes = 1 << 20

// orchestratorPatchOptions are `fugaro orchestrator patch`'s flags.
type orchestratorPatchOptions struct {
	cloudOptions
	// name is --name: which of the project's orchestrators the document lands
	// on (D3206, D3207). Empty is the project's own.
	name string
	// plan and backlog are --plan and --backlog: the node a cancel or an archive
	// lands on, the state node when neither is given.
	plan    string
	backlog bool
	file    string
	json    bool
	// answer is set for `orchestrator answer`, whose patch is built on the read
	// revision: a moved node is fixed by running it again, not by a new document.
	answer bool
	// build, when set, makes the patch out of the state this run reads, as
	// answer's is, and report prints what it did in place of the ops' count.
	build  func(orchestrator.State) (orchestrator.Patch, error)
	report func(io.Writer, *orchestratorTarget, orchestrator.State)
	// briefs are the long ones the document's brief_file fields named, stored
	// just before the write.
	briefs []itemBrief
}

func newOrchestratorPatchCmd() *cobra.Command {
	var o orchestratorPatchOptions
	cmd := &cobra.Command{
		Use:   "patch",
		Short: "Apply one typed patch document to the orchestrator's state",
		Long: "Apply one patch document (schemas/orchestrator-patch.schema.json) to the\n" +
			"project's orchestrator state, from -f's file or from stdin with -f -. The\n" +
			"document is validated and applied by the state model's own code, and the write\n" +
			"is conditional on the revision this run read, so a patch built from a state\n" +
			"somebody else has since changed is refused rather than landed on top of it.\n\n" +
			"A session lands every op but work_item_land, which is a person's own\n" +
			"(fugaro orchestrator land) — approving a work item or a plan's\n" +
			"items, setting the goal, closing a decision — on the person's behalf, whose\n" +
			"name an approval is recorded with. Stopping an item nothing is running is\n" +
			"yours too: a work_item_cancel moves a queued, failed or blocked item to\n" +
			"cancelled with the reason it was stopped for, and work_item_archive then takes\n" +
			"it out of the work list. Pausing one item needs no op of its own: an upsert\n" +
			"carrying hold true holds it, so the daemon's launch selection starts nothing\n" +
			"for it, and hold false releases it, with the approval already standing.\n" +
			"Nothing here asks for a confirmation, and\n" +
			"--json, a pipe and a coding agent's session work like any other command.\n" +
			"An item that is already running takes no approval: a work_item_approve of one\n" +
			"refuses the patch, and a plan_approve skips it. So it is, in a coding agent's\n" +
			"session, with one whose approval has used up its runs: only a person approves\n" +
			"it again. Before that a session's new approval goes on with the runs left.\n\n" +
			"An approval carries the digest of the spec it approves, which\n" +
			"`fugaro orchestrator state --json` prints for each item: an approval whose\n" +
			"digest is not the item's now is refused, and an edit to the spec revokes it.\n" +
			"An item may name brief_file, a file of up to 64 KB, instead of brief: a\n" +
			"relative path starts at the patch file's folder.\n" +
			"No flag, environment variable or field of the document makes this command the\n" +
			"daemon or the decision agent: the daemon's bookkeeping is the daemon's.\n\n" +
			"--plan and --backlog land work_item_cancel and work_item_archive ops on one\n" +
			"imported plan's node or the standing backlog's; `fugaro orchestrator state`\n" +
			"takes the same flags and prints the revision to build on. A running item is\n" +
			"cancelled only when its run never started or has ended. One that is landing\n" +
			"is cancelled too, and reads done if its pull request had merged already.\n\n" +
			"--name lands the document on one of the project's named orchestrators instead of\n" +
			"your own: `--name night` writes `<project>~night`'s nodes.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runOrchestratorPatch(cmd, &o) },
	}
	f := cmd.Flags()
	addOrchestratorNameFlag(cmd, &o.name)
	f.StringVar(&o.plan, "plan", "", "cancel or archive items of one imported plan's node, named by the plan's folder under `docs/`")
	f.BoolVar(&o.backlog, "backlog", false, "cancel or archive items of the standing backlog's node")
	f.StringVarP(&o.file, "file", "f", "", "the patch document to apply, or - to read it from stdin")
	f.BoolVar(&o.json, "json", false, "print machine-readable output")
	addCloudFlags(cmd, &o.cloudOptions)
	return cmd
}

// orchestratorPatchDoc is the document `patch --json` prints: the revision the
// write landed at and which class of actor made it.
type orchestratorPatchDoc struct {
	Version int    `json:"version"`
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Rev     int64  `json:"rev"`
	Actor   string `json:"actor"`
	Ops     int    `json:"ops"`
	// SkippedRunning is the items a plan approval left out because a run is going.
	SkippedRunning []string `json:"skipped_running,omitempty"`
	// SkippedRunsSpent is the items it left out because only the owner may approve
	// them again.
	SkippedRunsSpent []string `json:"skipped_runs_spent,omitempty"`
	// RunsLeft is, by item, what an agent session's approval left: it went on with
	// the count the item had.
	RunsLeft map[string]int `json:"runs_left,omitempty"`
}

// runsGoOn is what is left for each item p approved by a session that had a count
// before, and the line that says so.
func runsGoOn(s, next orchestrator.State, p orchestrator.Patch, by orchestrator.Class) (left map[string]int, line string) {
	if by == orchestrator.Person {
		return nil, ""
	}
	var said []string
	for _, id := range approvedIDs(p) {
		was, _ := s.Item(id)
		w, ok := next.Item(id)
		if !ok || w.Approved == nil || left[id] > 0 || was.Approved != nil && was.Approved.At.Equal(w.Approved.At) || !s.RunsGoOn(was) {
			continue
		}
		if left == nil {
			left = map[string]int{}
		}
		left[id] = next.RunsLeft(w)
		said = append(said, fmt.Sprintf("%s %d", safetext.Field(id), left[id]))
	}
	if len(said) == 0 {
		return nil, ""
	}
	return left, "runs left: " + strings.Join(said, ", ") + "\n"
}

// approvedIDs is every item p asks to approve.
func approvedIDs(p orchestrator.Patch) (ids []string) {
	for _, op := range p.Ops {
		if op.Approve != nil {
			ids = append(ids, op.Approve.ID)
		}
		if op.PlanApprove != nil {
			for _, it := range op.PlanApprove.Items {
				ids = append(ids, it.ID)
			}
		}
	}
	return ids
}

// approver is who sends p. At a person's own terminal a document that only
// approves is the person's word, which another approval of an item whose runs are
// used up needs; anything else is a session's. The marker is a mitigation: an
// agent that unsets it has its person's credentials and reads as the person.
func approver(cmd *cobra.Command, p orchestrator.Patch) orchestrator.Class {
	if approvalOps(p) == len(p.Ops) && agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())) == "" {
		return orchestrator.Person
	}
	return orchestrator.Session
}

// needOwner is the items p approves that only the owner may approve again.
func needOwner(s orchestrator.State, p orchestrator.Patch) (ids []string) {
	for _, id := range approvedIDs(p) {
		if w, ok := s.Item(id); ok && s.NeedsOwner(w) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// spentErr is the refusal of an approval only the owner may give, with the line
// that gives it, or nil for any other error.
func (o cloudOptions) spentErr(err error, s orchestrator.State, p orchestrator.Patch, name, node string) error {
	var spent *orchestrator.RunsSpentError
	if !errors.As(err, &spent) {
		return nil
	}
	if _, filed := s.Item(spent.ID); !filed {
		ran := spent.ID
		if spent.Twin != "" {
			ran = spent.Twin
		}
		return userErr("nothing was written: %s has run this task, so file it without its approval; then the owner approves it", safetext.Field(ran))
	}
	ids := needOwner(s, p)
	if len(ids) == 0 {
		// The document itself filed the item again.
		ids = []string{spent.ID}
	}
	if spent.Twin != "" {
		return userErr("nothing was written: %s has run this task, so the owner approves: %s", safetext.Field(spent.Twin), o.approveCommand(name, node, ids...))
	}
	return userErr("nothing was written: runs used up, so the owner approves again: %s", o.approveCommand(name, node, ids...))
}

// warnSpentNotApproved names the used-up items a session's plan approval skipped,
// with the owner's line for them, and returns their ids.
func (o cloudOptions) warnSpentNotApproved(cmd *cobra.Command, s orchestrator.State, p orchestrator.Patch, by orchestrator.Class, name string) []string {
	ids := needOwner(s, p)
	if by == orchestrator.Person || len(ids) == 0 {
		return nil
	}
	node := ""
	for _, op := range p.Ops {
		if op.PlanApprove != nil {
			node = op.PlanApprove.Node
		}
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Warning: runs used, so not approved. The owner approves: %s\n", o.approveCommand(name, node, ids...))
	return ids
}

// approvalOps counts the ops of p that approve something: a work item, or a
// plan's imported items. An approval is what decides two things this run does
// around the write — reading the name of the person whose credentials carry the
// patch, which the approval is recorded with, and reading back the issues the
// approved items came from (G4, D2741). Every other op needs neither.
func approvalOps(p orchestrator.Patch) int {
	n := 0
	for _, op := range p.Ops {
		switch op.Op {
		case orchestrator.OpWorkItemApprove:
			if op.Approve != nil {
				n++
			}
		case orchestrator.OpPlanApprove:
			if op.PlanApprove != nil {
				n++
			}
		}
	}
	return n
}

// patchShard is the node a document is applied to (D2735): the one an op of it
// names, or the state node when no op names one.
//
// Apply is handed one node's document and cannot see the others, which is what
// makes `plan_approve` name the node whose items it approves and what makes an
// item of another node unapprovable by it (itemOfNode, patch_plan.go). So the
// node has to be chosen before Apply runs, and the document itself is what says
// which: `plan_approve` is the only op of the vocabulary that names a node — a
// plan folder, or the standing backlog (D2706, D2717) — and a document with no
// approval op is the state node's, which is every document that was landed
// before the plans had nodes of their own.
//
// A document that would have to land on two nodes is refused rather than
// guessed at, and it is refused whole. One document lands on one node: an
// approval that rode beside an op of another node would half land, and nothing
// would say which half. So an approval travels on its own — a document that
// approves a node's items carries that approval and no other op — and a
// document naming two nodes (two plans, or a plan and the backlog) is refused
// with both named. The names are compared as the paths they build, so a plan
// written in two cases is one node here as it is everywhere else (PathPlan,
// specName).
func patchShard(id string, p orchestrator.Patch) (orchestrator.Shard, error) {
	shard := orchestrator.ShardState
	named, namedPath, others := "", "", 0
	for _, op := range p.Ops {
		if op.Op != orchestrator.OpPlanApprove || op.PlanApprove == nil {
			others++
			continue
		}
		name := op.PlanApprove.Node
		s, path, err := patchShardOf(id, name)
		if err != nil {
			return "", err
		}
		switch {
		case named == "":
			named, namedPath, shard = name, path, s
		case path != namedPath:
			return "", userErr("this document approves the items of two nodes (%s and %s), and one document lands on one node: send one document per node, and nothing was written", safetext.Field(named), safetext.Field(name))
		}
	}
	if named == "" {
		return shard, nil
	}
	if others > 0 {
		return "", userErr("this document approves the items of %s and carries %d other %s beside it: an approval lands on %s's own node and every other op of the vocabulary lands on the state node, and one document lands on one node; send the approval on its own, and nothing was written",
			safetext.Field(named), others, plural(others, "op", "ops"), safetext.Field(named))
	}
	return shard, nil
}

// patchShardOf is one node name as the shard it is and the path that shard
// stands at, inside the orchestrator id the command resolved: the standing
// backlog's, or a plan's. The name is checked here rather than by the node's
// construction so that a document naming something that is neither is refused
// with the fix printed and nothing read — the same refusal Apply gives an
// approval op, one step earlier. The id is the command's own resolution and
// never rebuilt here, so an approval of a named orchestrator's plan lands under
// the id the rest of the run acts on and not under the project's own.
func patchShardOf(id, name string) (orchestrator.Shard, string, error) {
	if name == orchestrator.BacklogNode {
		path, err := orchestrator.PathBacklog(id)
		if err != nil {
			return "", "", userErr("%v: nothing was written", err)
		}
		return orchestrator.ShardBacklog, path, nil
	}
	path, err := orchestrator.PathPlan(id, name)
	if err != nil {
		return "", "", userErr("an approval names %s as the node whose items it approves, and that is not a plan folder or the backlog: %v; nothing was written", safetext.Field(name), err)
	}
	return orchestrator.PlanShard(name), path, nil
}

func runOrchestratorPatch(cmd *cobra.Command, o *orchestratorPatchOptions) error {
	raw, err := readPatchDocument(cmd, o.file)
	if err != nil {
		return err
	}
	raw, o.briefs, err = patchBriefFiles(raw, filepath.Dir(o.file))
	if err != nil {
		return err
	}
	p, err := orchestrator.DecodePatch(raw)
	if err != nil {
		return userErr("the patch document is not one this release reads: %v", err)
	}
	return applyOrchestratorPatch(cmd, o, p)
}

// applyOrchestratorPatch lands p as a session. For answer and build it builds p
// on the revision this run reads; the save is still conditional on that read.
func applyOrchestratorPatch(cmd *cobra.Command, o *orchestratorPatchOptions, p orchestrator.Patch) error {
	ctx := cmd.Context()
	lc, db, err := openBudget(ctx, o.cloudOptions)
	if err != nil {
		return err
	}
	// The nodes of one orchestrator are written into the budget database, so
	// this writer asks the one ownership question every writer into it asks
	// (budgetDBUnadopted), before it reads anything: a patch is not a read of
	// somebody else's installation that happens to have no effect.
	if err := requireOwnBudgetDB(ctx, lc, db, "nothing was written"); err != nil {
		return err
	}
	// The id is resolved once, before the shard is chosen: the shard's paths are
	// built from it (patchShardOf), the node is built from it, and it is what the
	// run prints, so all three are one answer to which orchestrator this is.
	id, err := orchestratorIDFor(ctx, lc, o.name)
	if err != nil {
		return err
	}
	shard, err := flagShard(cmd, o.plan, o.backlog)
	if err != nil {
		return err
	}
	if shard == orchestrator.ShardState {
		shard, err = patchShard(id, p)
	} else {
		err = onlyStops(p)
	}
	if err != nil {
		return err
	}
	node, err := orchestratorNodeShard(db, id, shard)
	if err != nil {
		return err
	}
	s, etag, err := node.Load(ctx)
	if err != nil {
		return dbErr(lc, err, false)
	}
	// Every stamp in the document comes from the server's clock (D1230): a
	// laptop's own clock is what the order of the log and the lease must not
	// depend on, and it is not what an approval is dated with either.
	now, ok := db.ServerNow()
	if !ok {
		return userErr("the database answered without its own clock, and every stamp this patch writes comes from it (D1230)")
	}
	if o.build != nil {
		if p, err = o.build(s); err != nil {
			return err
		}
	}
	if o.answer || o.build != nil {
		p.BaseRev = s.Rev
	}
	actor := orchestrator.Actor{Class: approver(cmd, p), Now: now}
	approvals := approvalOps(p)
	if approvals > 0 {
		// An approval is recorded with the name of the person whose credentials
		// carried the patch, and a session acts for that person (D1225 as amended
		// 2026-11-29), so the name is read before the patch is applied.
		name, err := authenticatedUser(ctx, lc)
		if err != nil {
			return userErr("an approval is recorded with the name of the person whose credentials sent it, and this run could not read who they belong to: %v", err)
		}
		actor.Name, actor.RunsPerTask = name, publishedRunsPerTask(ctx, lc)
	}
	runs, err := endedRuns(ctx, cmd, lc, db, s, p, now)
	if runs.env != nil {
		defer runs.env.Close()
	}
	if err != nil {
		return err
	}
	actor.EndedRuns, actor.LostRuns = runs.ended, runs.lost
	next, err := orchestrator.Apply(s, p, actor)
	if err != nil {
		if errors.Is(err, orchestrator.ErrStaleRev) {
			return userErr("%v: read the state again with %s and build the patch from the revision it prints", err, o.stateCommand())
		}
		if running := (*orchestrator.ItemRunningError)(nil); errors.As(err, &running) {
			return userErr("%v: nothing was written", running)
		}
		if refused := o.spentErr(err, s, p, o.name, o.nodeName()); refused != nil {
			return refused
		}
		return userErr("%v: nothing was written", err)
	}
	// The issues an approved item came from are read back after Apply and before
	// the write (G4, D2741): the item carries the issue's id and a hash of its
	// body and never the body itself, so the body is fetched and printed here —
	// the evidence the approval rests on — and a body that no longer hashes to
	// what the item pins refuses the patch with nothing written.
	if approvals > 0 {
		issues, err := approvedIssues(ctx, s, next, p)
		if err != nil {
			return err
		}
		if issues != "" && !o.json {
			fmt.Fprint(cmd.OutOrStdout(), issues)
		}
	}
	if slices.ContainsFunc(o.briefs, func(b itemBrief) bool { return b.long != "" }) {
		if runs.env == nil {
			env, err := openCloudFor(ctx, lc)
			if err != nil {
				return err
			}
			defer env.Close()
			runs.env = env
		}
		if err := storeBriefs(ctx, runs.env.bucket, o.briefs); err != nil {
			return err
		}
	}
	// Last before the write: from here on none of these runs can start.
	stopped := 0
	resend := func() {
		if stopped > 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %d %s told to stop but not cancelled here: send the patch again\n", stopped, plural(stopped, "run was", "runs were"))
		}
	}
	for _, run := range runs.unstarted {
		fenced, err := fenceUnstarted(ctx, run.store, run.id)
		if fenced {
			stopped++
		}
		if err != nil {
			resend()
			return err
		}
	}
	if err := node.Save(ctx, next, etag); err != nil {
		resend()
		if errors.Is(err, orchestrator.ErrStateMoved) && (o.answer || o.build != nil) {
			return userErr("the state node moved while this ran, so nothing was written: run the command again")
		}
		if errors.Is(err, orchestrator.ErrStateMoved) {
			return userErr("the state node moved since this run read it (rev %d), so the patch was not written: read the state again with %s and build the patch from the revision it prints", s.Rev, o.stateCommand())
		}
		return dbErr(lc, err, true)
	}
	logPersonWrite(cmd, db, id, node.Path(), s, next, p)
	skipped, spent := warnRunningNotApproved(cmd, s, p), o.warnSpentNotApproved(cmd, s, p, actor.Class, o.name)
	left, goesOn := runsGoOn(s, next, p, actor.Class)
	w := cmd.OutOrStdout()
	if o.json {
		return writeJSON(w, orchestratorPatchDoc{
			Version: orchestratorOutputVersion, Kind: "patch", ID: id,
			Rev: next.Rev, Actor: string(actor.Class), Ops: len(p.Ops), SkippedRunning: skipped, SkippedRunsSpent: spent, RunsLeft: left,
		})
	}
	if o.report != nil {
		o.report(w, &orchestratorTarget{lc: lc, id: id, node: node, db: db}, next)
		fmt.Fprint(w, goesOn)
		return nil
	}
	fmt.Fprintf(w, "wrote %d %s as a %s: orchestrator %s is at rev %d\n",
		len(p.Ops), plural(len(p.Ops), "op", "ops"), actor.Class, safetext.Field(id), next.Rev)
	fmt.Fprint(w, goesOn)
	return nil
}

// publishedRunsPerTask is the limit a new approval stores: the published one and
// never this checkout's own, which any session may edit. One that cannot be read
// is unset, and so the default.
func publishedRunsPerTask(ctx context.Context, lc *localcfg.Config) projectpolicy.RunsPerTask {
	p, _, err := projectPolicyRead(ctx, lc)
	if err != nil || p == nil {
		return 0
	}
	return p.RunsPerTask
}

// stateCommand is the read that prints the node this patch lands on.
func (o *orchestratorPatchOptions) stateCommand() string {
	switch c := orchestratorStateCommand(o.name); {
	case o.plan != "":
		return c + " --plan " + safetext.Field(o.plan)
	case o.backlog:
		return c + " --backlog"
	default:
		return c
	}
}

// warnRunningNotApproved names the running items a plan approval skipped, and
// returns their ids.
func warnRunningNotApproved(cmd *cobra.Command, s orchestrator.State, p orchestrator.Patch) (skipped []string) {
	var names []string
	for _, op := range p.Ops {
		if op.PlanApprove == nil {
			continue
		}
		for _, it := range op.PlanApprove.Items {
			w, ok := s.Item(it.ID)
			var running *orchestrator.ItemRunningError
			if !ok || !errors.As(orchestrator.Approvable(s, w), &running) {
				continue
			}
			name := it.ID
			if running.Twin != "" {
				name += " (as " + running.Twin + ")"
			}
			skipped, names = append(skipped, it.ID), append(names, name)
		}
	}
	if len(names) > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "Warning: already running, so not approved: %s\n", safetext.OneLine(strings.Join(names, ", ")))
	}
	return skipped
}

// onlyStops refuses any op but a cancel or an archive: the commands that own a
// plan's node and the backlog's write everything else there.
func onlyStops(p orchestrator.Patch) error {
	for _, op := range p.Ops {
		if op.Op != orchestrator.OpWorkItemCancel && op.Op != orchestrator.OpWorkItemArchive {
			return userErr("--plan and --backlog take work_item_cancel and work_item_archive only, and this document carries %s: nothing was written", safetext.Field(string(op.Op)))
		}
	}
	return nil
}

// patchRuns is what the runs of a patch's cancelled items came to. env is nil
// when no item needed one, and is the caller's to close.
type patchRuns struct {
	env *cloudEnv
	// ended is the runs nothing is running, lost and unstarted ones included.
	ended []string
	// lost is the runs nothing will ever report on.
	lost []string
	// unstarted is the runs the caller fences before it writes.
	unstarted []unstartedRun
}

type unstartedRun struct {
	id    string
	store *runstore.Store
}

// endedRuns reads the runs of p's cancelled items that are still open: one that
// failed, was refused or was cancelled is over; so is one past its time limit
// whose execution the platform deleted; and one past the window the daemon may
// still be starting it in never started. A read that fails refuses the patch.
func endedRuns(ctx context.Context, cmd *cobra.Command, lc *localcfg.Config, db *rtdb.Client, s orchestrator.State, p orchestrator.Patch, now time.Time) (runs patchRuns, err error) {
	for _, op := range p.Ops {
		if op.Op != orchestrator.OpWorkItemCancel || op.Cancel == nil {
			continue
		}
		w, it, ok := s.RunningAttempt(op.Cancel.ID)
		if !ok {
			continue
		}
		if runs.env == nil {
			if runs.env, err = openCloudFor(ctx, lc); err != nil {
				return runs, err
			}
		}
		view := &orchestratorRunView{bucket: runs.env.bucket.Bucket, env: runs.env, db: db, warn: cmd.ErrOrStderr()}
		reports, err := view.Runs(ctx, []string{it.RunID})
		if err != nil {
			return runs, err
		}
		if len(reports) != 1 {
			continue
		}
		r := reports[0]
		if r.Finished {
			switch r.Outcome {
			case orchestrator.OutcomeFailed, orchestrator.OutcomeRefused, orchestrator.OutcomeCancelled:
				runs.ended = append(runs.ended, it.RunID)
			}
			continue
		}
		if errors.Is(r.ExecutionErr, errExecutionDeleted) && !r.Deadline.IsZero() && now.After(r.Deadline) {
			runs.ended, runs.lost = append(runs.ended, it.RunID), append(runs.lost, it.RunID)
			continue
		}
		if r.Started || !r.Deadline.IsZero() || now.Sub(it.At) < orchestrator.ClaimTTL {
			continue
		}
		if orchestrator.SpecDigest(w) != it.SpecDigest {
			// The repository may be what changed, and the run belongs to the old one.
			return runs, userErr("%s was edited after its attempt began: send the patch again once the orchestrator has closed that attempt", safetext.Field(w.ID))
		}
		going, err := launchedExecutions{env: runs.env}.RunGoing(ctx, it.RunID)
		if err != nil {
			return runs, err
		}
		if going {
			continue
		}
		slug, err := runs.env.repoSlug(withoutCheckout(ctx), w.Repo, checkoutOf(withoutCheckout(ctx), w.Repo))
		if err != nil {
			return runs, err
		}
		runs.ended = append(runs.ended, it.RunID)
		runs.unstarted = append(runs.unstarted, unstartedRun{it.RunID, runstore.Open(runs.env.bucket.Bucket, slug, it.RunID)})
	}
	return runs, nil
}

// fenceUnstarted keeps a run that never started from starting, with the marker
// every launch checks before and after its claim. A launch already going is an
// error, and no marker is written for it. One that began since that read, and is
// past both checks, holds a fresh claim or left its record, and is an error too.
// fenced is whether the run was told to stop and the error, if any, does not say so.
func fenceUnstarted(ctx context.Context, run *runstore.Store, id string) (fenced bool, err error) {
	return fenceWith(ctx, run, id, run.RequestCancel)
}

// fenceWith is fenceUnstarted with the marker mark writes.
func fenceWith(ctx context.Context, run *runstore.Store, id string, mark func(context.Context) error) (fenced bool, err error) {
	starting, err := launchStarting(ctx, run)
	if err != nil {
		return false, err
	}
	if starting {
		return false, userErr("run %s is starting: try again in ten minutes", safetext.Field(id))
	}
	if err := mark(ctx); errors.Is(err, runstore.ErrCancelled) {
		return false, cancelledRun(id)
	} else if err != nil {
		return false, remote(fmt.Errorf("writing the cancel marker: %w", err))
	}
	if starting, err = launchStarting(ctx, run); err != nil {
		return true, err
	}
	if starting {
		return false, userErr("run %s is starting, and was told to stop: try again in ten minutes", safetext.Field(id))
	}
	return true, nil
}

// cancelledRun refuses a run someone cancelled before it started.
func cancelledRun(id string) error {
	return userErr("run %s: %w; start a new one", task.ShortRun(id), runstore.ErrCancelled)
}

// refuseMarked refuses to start a stored run that is marked: one the daemon began
// to replace goes on being replaced, and one anyone cancelled stays cancelled.
func refuseMarked(ctx context.Context, run *runstore.Store, id string) error {
	replaced, err := run.Replaced(ctx)
	switch {
	case errors.Is(err, runstore.ErrCancelled):
		return cancelledRun(id)
	case err != nil:
		return remote(err)
	case replaced:
		return staleTask(id, "its replacement had begun")
	}
	return nil
}

func staleTask(id, why string) error {
	return &orchestrator.LaunchHeld{By: "its stored task", CycleGoesOn: true,
		Err: fmt.Errorf("run %s: %w: %s", task.ShortRun(id), orchestrator.ErrStaleTask, why)}
}

// launchStarting reports whether a launch of run holds a fresh claim or left its
// record.
func launchStarting(ctx context.Context, run *runstore.Store) (bool, error) {
	claim, err := absent(run.ReadClaim(ctx))
	if err != nil {
		return false, remote(err)
	}
	launch, err := absent(run.ReadLaunch(ctx))
	if err != nil {
		return false, remote(err)
	}
	return launch != nil || claim != nil && time.Since(claim.At) < runstore.ClaimTTL, nil
}

func newOrchestratorAnswerCmd() *cobra.Command {
	var o orchestratorPatchOptions
	cmd := &cobra.Command{
		Use:   "answer <decision-id> [answer]",
		Short: "Answer one open decision",
		Long: "Close one decision on the orchestrator's state, as a decision_resolve patch\n" +
			"built on the revision this run reads. A breaker-tripped-* question's answer\n" +
			"defaults to \"resume\"; any other question needs its answer.\n" +
			"No answer is needed to restart work: a dependency's breaker closes by itself\n" +
			"(see `fugaro orchestrator breaker reset`), and a workspace's refusal pauses\n" +
			"the daemon for an hour at most; answering ends that pause sooner.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			answer := "resume"
			switch {
			case len(args) == 2:
				answer = args[1]
			case !strings.HasPrefix(args[0], orchestrator.BreakerDecisionID+"-"):
				return userErr("%s is not a breaker question, so it takes an answer: pass it after the id", safetext.Field(args[0]))
			}
			o.answer = true
			return applyOrchestratorPatch(cmd, &o, orchestrator.Patch{Ops: []orchestrator.Op{{
				Op: orchestrator.OpDecisionResolve, Resolve: &orchestrator.ResolveOp{ID: args[0], Answer: answer},
			}}})
		},
	}
	addOrchestratorNameFlag(cmd, &o.name)
	cmd.Flags().BoolVar(&o.json, "json", false, "print machine-readable output")
	addCloudFlags(cmd, &o.cloudOptions)
	return cmd
}

// logPersonWrite logs a person's patch that has landed on node: the items it
// moved, approved or archived, else one line naming its ops.
func logPersonWrite(cmd *cobra.Command, db *rtdb.Client, id, node string, prev, next orchestrator.State, p orchestrator.Patch) {
	if len(p.Ops) == 0 {
		return
	}
	entries := orchestrator.ChangeEntries(node, prev, next, orchestrator.ActorPerson)
	if len(entries) == 0 {
		kinds := make([]string, len(p.Ops))
		for i, op := range p.Ops {
			kinds[i] = string(op.Op)
		}
		// Each node counts its own revisions, so the time keeps two nodes' apart.
		entries = []orchestrator.Entry{{Subject: "patch", Actor: orchestrator.ActorPerson, Text: strings.Join(kinds, ", "),
			Transition: fmt.Sprintf("patch-r%d-%d", next.Rev, time.Now().UnixMilli())}}
	}
	appendAudit(cmd.Context(), db, id, entries, cmd.ErrOrStderr())
}

// appendAudit logs a write that has landed. A log that cannot be written is
// warned about, because the write stands.
func appendAudit(ctx context.Context, db *rtdb.Client, id string, entries []orchestrator.Entry, warn io.Writer) {
	log, err := orchestrator.NewAudit(db, id, db.ServerNow)
	if err == nil {
		_, err = log.AppendAll(ctx, entries)
	}
	if err != nil {
		fmt.Fprintf(warn, "written, but not logged: %s\n", safetext.OneLine(err.Error()))
	}
}

// readPatchDocument reads the patch from -f's file, or from stdin for "-".
func readPatchDocument(cmd *cobra.Command, file string) ([]byte, error) {
	switch file {
	case "":
		return nil, userErr("a patch document is what this command applies: pass -f <file>, or -f - to read it from stdin")
	case "-":
		if stdinIsTerminal(cmd.InOrStdin()) {
			return nil, userErr("-f - reads the patch from stdin, and stdin is a terminal: pipe the document in, or pass -f <file>")
		}
		return readAllLimited(cmd.InOrStdin(), maxPatchDocumentBytes, "the patch document on stdin")
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, userErr("reading the patch document %s: %v", safetext.Field(file), err)
	}
	defer f.Close()
	return readAllLimited(f, maxPatchDocumentBytes, fmt.Sprintf("the patch document %s", safetext.Field(file)))
}

// readAllLimited reads r whole and refuses what is over the limit rather than
// cutting it: half a document is not a patch, and the format's own validation
// would report the cut rather than the size.
func readAllLimited(r io.Reader, limit int64, what string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, userErr("reading %s: %v", what, err)
	}
	if int64(len(data)) > limit {
		return nil, userErr("%s is over %d bytes, which is more than the %d ops a patch holds can take", what, limit, orchestrator.MaxOps)
	}
	return data, nil
}
