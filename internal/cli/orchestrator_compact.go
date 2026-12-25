package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// orchestratorCompactOptions are `fugaro orchestrator compact`'s flags.
type orchestratorCompactOptions struct {
	cloudOptions
	// name is --name: which of the project's orchestrators is compacted
	// (D3206, D3207). Empty is the project's own.
	name string
	// plan is --plan: one imported plan's node instead of the state node
	// (D2735), named by the plan's folder under docs/.
	plan string
	// backlog is --backlog: the standing backlog's node instead of the state
	// node.
	backlog bool
	dryRun  bool
	json    bool
}

func newOrchestratorCompactCmd() *cobra.Command {
	var o orchestratorCompactOptions
	cmd := &cobra.Command{
		Use:   "compact",
		Short: "Drop the state's aged-out history until it is back under its size target",
		Long: "Compact the project's orchestrator state: drop the history the loop no longer\n" +
			"needs — the lapsed pause questions, the finished items, the resolved decisions\n" +
			"and the old intents and facts its own retention would drop — until the node is\n" +
			"back under its compact target. It is the way out of a node over its size\n" +
			"target, where every other write is refused: it only ever shrinks, so it lands\n" +
			"where nothing else can, and it drops nothing a live reader needs.\n\n" +
			"The daemon runs it by itself, before each tick's fold and over every node it\n" +
			"works, so a node corrects itself with no person. This command is the same\n" +
			"compaction by hand. --dry-run prints what it would drop and writes nothing; a\n" +
			"node already under the target is left alone and no revision is spent. There is\n" +
			"no confirmation and nothing waits on stdin.\n\n" +
			"--plan compacts one imported plan's node — `--plan job-model` is the node the\n" +
			"plan's items live in — and --backlog the standing backlog's, each beside the\n" +
			"state node and each with its own size target (D2735). Give at most one of them.\n\n" +
			"--name compacts one of the project's named orchestrators instead of the\n" +
			"project's own: `--name night` compacts `<project>~night`.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runOrchestratorCompact(cmd, &o) },
	}
	f := cmd.Flags()
	addOrchestratorNameFlag(cmd, &o.name)
	f.StringVar(&o.plan, "plan", "", "compact one imported plan's node, named by the plan's folder under `docs/`")
	f.BoolVar(&o.backlog, "backlog", false, "compact the standing backlog's node")
	f.BoolVar(&o.dryRun, "dry-run", false, "print what a compaction would drop and write nothing")
	f.BoolVar(&o.json, "json", false, "print machine-readable output")
	addCloudFlags(cmd, &o.cloudOptions)
	return cmd
}

// flagShard is the node --plan and --backlog name: the state node when neither
// flag was given, the plan's or the backlog's otherwise (D2735). The two flags
// name two different nodes, so giving both is refused rather than resolved to
// one of them.
func flagShard(cmd *cobra.Command, plan string, backlog bool) (orchestrator.Shard, error) {
	switch {
	case plan == "" && cmd.Flags().Changed("plan"):
		return "", userErr("--plan needs a plan's folder name")
	case plan != "" && backlog:
		return "", userErr("--plan and --backlog name two different nodes: give one of them")
	case plan != "":
		return orchestrator.PlanShard(plan), nil
	case backlog:
		return orchestrator.ShardBacklog, nil
	}
	return orchestrator.ShardState, nil
}

// orchestratorCompactDoc is the document `compact --json` prints. rev is absent
// for a dry run — nothing was written, so there is no revision to report — and
// present for a write.
type orchestratorCompactDoc struct {
	Version int    `json:"version"`
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	// Node is which of the orchestrator's nodes the compaction acted on:
	// `state` for the default, `backlog` for --backlog and the plan's own
	// folder name for --plan (orchestrator.ShardName). A consumer that dropped
	// it would read a plan node's report as the state node's.
	Node    string `json:"node"`
	DryRun  bool   `json:"dry_run,omitempty"`
	Rev     *int64 `json:"rev,omitempty"`
	Before  int    `json:"before"`
	After   int    `json:"after"`
	Reached bool   `json:"reached"`
	// Section is the section holding the most bytes of a node the compaction
	// could not bring under target: `reached: false` alone does not say where
	// the room has to come from.
	Section string                     `json:"section,omitempty"`
	Dropped []orchestrator.CompactDrop `json:"dropped,omitempty"`
	Aged    []orchestrator.AgedItem    `json:"aged,omitempty"`
}

func runOrchestratorCompact(cmd *cobra.Command, o *orchestratorCompactOptions) error {
	ctx := cmd.Context()
	shard, err := flagShard(cmd, o.plan, o.backlog)
	if err != nil {
		return err
	}
	t, err := openOrchestratorShard(ctx, o.cloudOptions, shard, o.name)
	if err != nil {
		return err
	}
	// The node's own name, for the audit line and the printed report: a plan
	// node is named by its plan and never by its path, because the audit log
	// refuses a subject carrying `/` (ShardName).
	node := orchestrator.ShardName(shard)
	s, etag, err := t.node.Load(ctx)
	if err != nil {
		return dbErr(t.lc, err, false)
	}
	// Every stamp this write carries is the server's (D1230), and the
	// compaction's own report is read against it: an hour-old workspace
	// question is droppable here or not by the database's clock and no other.
	now, ok := t.db.ServerNow()
	if !ok {
		return userErr("the database answered without its own clock, and the compaction is timed by it (D1230)")
	}
	_, rep := orchestrator.Compact(s, now)
	if len(rep.Dropped) == 0 {
		return printOrchestratorCompact(cmd, o, t.id, node, rep, nil, o.dryRun)
	}
	if o.dryRun {
		return printOrchestratorCompact(cmd, o, t.id, node, rep, nil, true)
	}
	// The write goes into the budget database, so it asks the one ownership
	// question every writer into it asks, before anything is read as a change.
	if err := requireOwnBudgetDB(ctx, t.lc, t.db, "nothing was written"); err != nil {
		return err
	}
	// The op carries nothing: Compact is deterministic, so Apply recomputes the
	// same document from the same state and the same server time. It is a
	// person's write — a session acting for one may run it too — and the size
	// fence admits it over target only because it strictly shrinks.
	next, err := orchestrator.Apply(s,
		orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{{Op: orchestrator.OpCompact}}},
		orchestrator.Actor{Class: orchestrator.Person, Now: now})
	if err != nil {
		return userErr("%v: nothing was written", err)
	}
	if err := t.node.Save(ctx, next, etag); err != nil {
		if errors.Is(err, orchestrator.ErrStateMoved) {
			return userErr("the state node moved since this run read it (rev %d), so nothing was written: read it again and run the compaction again", s.Rev)
		}
		return dbErr(t.lc, err, true)
	}
	// One line per compaction, the same one the daemon appends (D1229): the log
	// is where `fugaro orchestrator events` reads what a write did, and the
	// person's own compaction is a write like the daemon's. It is evidence of the
	// write, which has already landed, so a log that cannot be appended is
	// reported rather than hidden.
	audit, err := orchestrator.NewAudit(t.db, t.id, t.db.ServerNow)
	if err != nil {
		return userErr("%v", err)
	}
	// The compaction's own line and one per item the aging rule took out of the
	// live list, in one batch (Audit.AppendAll): a long tail costs one remote
	// write, and `fugaro orchestrator events` still shows an item the work list
	// has forgotten, with its id, run and outcome.
	entries := append([]orchestrator.Entry{{
		Subject:    node,
		Transition: orchestrator.CompactTransition(next.Rev),
		Text:       rep.Text(),
	}}, rep.AgedEntries()...)
	for i := range entries {
		entries[i].Actor = orchestrator.ActorPerson
	}
	if _, err := audit.AppendAll(ctx, entries); err != nil {
		return dbErr(t.lc, err, true)
	}
	return printOrchestratorCompact(cmd, o, t.id, node, rep, &next.Rev, false)
}

// printOrchestratorCompact prints one compaction's report: the drops by kind,
// the bytes before and after, and — for a write — the revision it landed at. A
// report with no drop is the node already under its target, which the command
// prints and leaves alone.
//
// node is which of the orchestrator's nodes was compacted, and it is named in
// the line wherever it is not the state node: `--plan job-model` reads as the
// plan node of that name, and a line about the state node's bytes would be a
// lie about which node the person has to look at.
func printOrchestratorCompact(cmd *cobra.Command, o *orchestratorCompactOptions, id, node string, rep orchestrator.CompactReport, rev *int64, dryRun bool) error {
	w := cmd.OutOrStdout()
	if o.json {
		return writeJSON(w, orchestratorCompactDoc{
			Version: orchestratorOutputVersion, Kind: "compact", ID: id, Node: node, DryRun: dryRun, Rev: rev,
			Before: rep.Before, After: rep.After, Reached: rep.Reached, Section: rep.Section, Dropped: rep.Dropped, Aged: rep.Aged,
		})
	}
	where := "orchestrator " + safetext.Field(id)
	if node != orchestrator.StateNode {
		where = fmt.Sprintf("the %s node of orchestrator %s", safetext.Field(node), safetext.Field(id))
	}
	// The section that holds the bytes, said whenever the node did not reach the
	// target: `reached: false` alone is not an answer to "why".
	stuck := ""
	if !rep.Reached {
		stuck = fmt.Sprintf("; most of it is %s", safetext.Field(rep.Section))
	}
	switch {
	case len(rep.Dropped) == 0 && rep.Reached:
		fmt.Fprintf(w, "nothing to compact: %s is at %d bytes, under the compact target of %d\n",
			where, rep.After, orchestrator.CompactTarget)
	case len(rep.Dropped) == 0:
		// The node is over its target and nothing droppable is left: the work in
		// flight, the open questions and the protected intents fill it, and a
		// compaction drops none of those (Compact). Saying "nothing to compact"
		// here would read as a node already under the target.
		fmt.Fprintf(w, "%s stays at %d bytes, over the compact target of %d: nothing droppable is left%s\n",
			where, rep.After, orchestrator.CompactTarget, stuck)
	case dryRun:
		fmt.Fprintf(w, "would compact %s: %s; nothing was written\n", where, rep.Text())
	default:
		fmt.Fprintf(w, "compacted %s at rev %d: %s%s\n", where, *rev, rep.Text(), stuck)
	}
	return nil
}
