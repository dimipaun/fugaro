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
	name   string
	dryRun bool
	json   bool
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
			"The daemon runs it by itself, before each tick's fold, so a node corrects\n" +
			"itself with no person. This command is the same compaction by hand. --dry-run\n" +
			"prints what it would drop and writes nothing; a node already under the target\n" +
			"is left alone and no revision is spent. There is no confirmation and nothing\n" +
			"waits on stdin.\n\n" +
			"--name compacts one of the project's named orchestrators instead of the\n" +
			"project's own: `--name night` compacts `<project>~night`.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runOrchestratorCompact(cmd, &o) },
	}
	f := cmd.Flags()
	addOrchestratorNameFlag(cmd, &o.name)
	f.BoolVar(&o.dryRun, "dry-run", false, "print what a compaction would drop and write nothing")
	f.BoolVar(&o.json, "json", false, "print machine-readable output")
	addCloudFlags(cmd, &o.cloudOptions)
	return cmd
}

// orchestratorCompactDoc is the document `compact --json` prints. rev is absent
// for a dry run — nothing was written, so there is no revision to report — and
// present for a write.
type orchestratorCompactDoc struct {
	Version int    `json:"version"`
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	DryRun  bool   `json:"dry_run,omitempty"`
	// Rev is a pointer for the same reason the state document's is: a real
	// compaction of a fresh node lands at revision 1, and a writer that dropped
	// the field as an empty value would fail the contract. Absent means a dry
	// run.
	Rev     *int64                     `json:"rev,omitempty"`
	Before  int                        `json:"before"`
	After   int                        `json:"after"`
	Reached bool                       `json:"reached"`
	Dropped []orchestrator.CompactDrop `json:"dropped,omitempty"`
}

func runOrchestratorCompact(cmd *cobra.Command, o *orchestratorCompactOptions) error {
	ctx := cmd.Context()
	t, err := openOrchestrator(ctx, o.cloudOptions, o.name)
	if err != nil {
		return err
	}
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
		return printOrchestratorCompact(cmd, o, t.id, rep, nil, o.dryRun)
	}
	if o.dryRun {
		return printOrchestratorCompact(cmd, o, t.id, rep, nil, true)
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
	if _, err := audit.Append(ctx, orchestrator.Entry{
		Subject:    orchestrator.StateNode,
		Transition: orchestrator.CompactTransition(next.Rev),
		Text:       rep.Text(),
	}); err != nil {
		return dbErr(t.lc, err, true)
	}
	return printOrchestratorCompact(cmd, o, t.id, rep, &next.Rev, false)
}

// printOrchestratorCompact prints one compaction's report: the drops by kind,
// the bytes before and after, and — for a write — the revision it landed at. A
// report with no drop is the node already under its target, which the command
// prints and leaves alone.
func printOrchestratorCompact(cmd *cobra.Command, o *orchestratorCompactOptions, id string, rep orchestrator.CompactReport, rev *int64, dryRun bool) error {
	w := cmd.OutOrStdout()
	if o.json {
		return writeJSON(w, orchestratorCompactDoc{
			Version: orchestratorOutputVersion, Kind: "compact", ID: id, DryRun: dryRun, Rev: rev,
			Before: rep.Before, After: rep.After, Reached: rep.Reached, Dropped: rep.Dropped,
		})
	}
	switch {
	case len(rep.Dropped) == 0 && rep.Reached:
		fmt.Fprintf(w, "nothing to compact: orchestrator %s is at %d bytes, under the compact target of %d\n",
			safetext.Field(id), rep.After, orchestrator.CompactTarget)
	case len(rep.Dropped) == 0:
		// The node is over its target and nothing droppable is left: the work in
		// flight, the open questions and the protected intents fill it, and a
		// compaction drops none of those (Compact). Saying "nothing to compact"
		// here would read as a node already under the target.
		fmt.Fprintf(w, "orchestrator %s stays at %d bytes, over the compact target of %d: nothing droppable is left\n",
			safetext.Field(id), rep.After, orchestrator.CompactTarget)
	case dryRun:
		fmt.Fprintf(w, "would compact orchestrator %s: %s; nothing was written\n", safetext.Field(id), rep.Text())
	default:
		fmt.Fprintf(w, "compacted orchestrator %s at rev %d: %s\n", safetext.Field(id), *rev, rep.Text())
	}
	return nil
}
