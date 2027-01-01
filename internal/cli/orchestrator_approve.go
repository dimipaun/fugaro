package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/shellword"
)

// What an approval prints of a brief: --dry-run prints the whole of it.
const (
	approvedBriefLines = 5
	approvedBriefRunes = 400
)

// maxApprovalHints is how many waiting items `state` names a command for: a
// backlog the issue sync fills may hold hundreds.
const maxApprovalHints = 10

// orchestratorApprovalsDoc is what `approve --json` prints when it approves
// nothing: the items waiting, or the named ones under --dry-run.
type orchestratorApprovalsDoc struct {
	Version int                        `json:"version"`
	Kind    string                     `json:"kind"`
	ID      string                     `json:"id"`
	Items   []orchestratorApprovalItem `json:"items"`
}

type orchestratorApprovalItem struct {
	ID         string   `json:"id"`
	Node       string   `json:"node"`
	Title      string   `json:"title"`
	Repo       string   `json:"repo"`
	Phase      string   `json:"phase"`
	Digest     string   `json:"digest"`
	ApprovedBy string   `json:"approved_by,omitempty"`
	WaitsFor   []string `json:"waits_for,omitempty"`
	Brief      string   `json:"brief,omitempty"`
	Command    string   `json:"command"`
	// Issue is the GitHub issue the item came from, under --dry-run alone.
	Issue *issueReadDoc `json:"issue,omitempty"`
}

func newOrchestratorApproveCmd() *cobra.Command {
	var o orchestratorPatchOptions
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "approve [item]...",
		Short: "Approve queued items, or list the ones waiting for approval",
		Long: "Approve work items as they stand in the queue now, so the daemon may spend\n" +
			"money on them, and print what was approved. It asks nothing. An item that is\n" +
			"already running is refused. One whose approval has used up its runs is\n" +
			"approved again by a person only: a coding agent's session is refused,\n" +
			"and before that its approval goes on with the runs left.\n\n" +
			"With no item it approves nothing: it lists the items waiting for approval,\n" +
			"in your queue, its plans and the backlog, with the command for each.\n\n" +
			"--dry-run prints the named items with their whole briefs and approves\n" +
			"nothing. --plan and --backlog name the node the items are in.\n" +
			"`fugaro orchestrator unapprove` takes an approval back.",
		RunE: func(cmd *cobra.Command, args []string) error {
			ids := uniqueIDs(args)
			switch {
			case len(ids) == 0:
				return listApprovals(cmd, &o)
			case dryRun:
				return previewApproval(cmd, &o, ids)
			}
			o.build = func(s orchestrator.State) (orchestrator.Patch, error) {
				items, err := o.namedItems(s, ids)
				if err != nil {
					return orchestrator.Patch{}, err
				}
				var p orchestrator.Patch
				for _, w := range items {
					p.Ops = append(p.Ops, orchestrator.Op{Op: orchestrator.OpWorkItemApprove,
						Approve: &orchestrator.ApproveOp{ID: w.ID, SpecDigest: orchestrator.SpecDigest(w)}})
				}
				return p, nil
			}
			o.report = func(out io.Writer, t *orchestratorTarget, s orchestrator.State) {
				for _, id := range ids {
					w, _ := s.Item(id)
					fmt.Fprint(out, "approved ")
					printApprovalItem(out, s, w, nil)
					start := w.Brief
					if lines := strings.SplitN(start, "\n", approvedBriefLines+1); len(lines) > approvedBriefLines {
						start = strings.Join(lines[:approvedBriefLines], "\n")
					}
					fmt.Fprintln(out, orchestrator.Fenced(start, approvedBriefRunes))
					if w.BriefSHA256 != "" || strings.TrimSpace(w.Brief[len(start):]) != "" || utf8.RuneCountInString(start) > approvedBriefRunes {
						fmt.Fprintf(out, "  only the start of the brief: %s --dry-run prints it all\n", o.approveCommand(o.name, o.nodeName(), id))
					}
				}
				// Last: it may read other nodes, and the approval has landed.
				waits := approvalWaits(cmd.Context(), t, s)
				for _, id := range ids {
					w, _ := s.Item(id)
					if needs := waits(s, w); len(needs) > 0 {
						fmt.Fprintf(out, "%s waits for %s\n", safetext.Field(id), safetext.OneLine(strings.Join(needs, ", ")))
					}
				}
			}
			return applyOrchestratorPatch(cmd, &o, orchestrator.Patch{})
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print the named items with their whole briefs and approve nothing")
	addApprovalFlags(cmd, &o)
	return cmd
}

func newOrchestratorUnapproveCmd() *cobra.Command {
	var o orchestratorPatchOptions
	cmd := &cobra.Command{
		Use:   "unapprove <item>...",
		Short: "Take back the approval of items that have not started",
		Long: "Take back the approval of items no run is going for, so the daemon starts\n" +
			"nothing for them until they are approved again. A running item is\n" +
			"refused: `fugaro cancel` stops its run. So is one in review:\n" +
			"`fugaro orchestrator pause` keeps it from landing.\n\n" +
			"--plan and --backlog name the node the items are in.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ids := uniqueIDs(args)
			o.build = func(s orchestrator.State) (orchestrator.Patch, error) {
				items, err := o.namedItems(s, ids)
				if err != nil {
					return orchestrator.Patch{}, err
				}
				var p orchestrator.Patch
				for _, w := range items {
					switch {
					case w.Phase == orchestrator.PhaseReview:
						return p, userErr("%s is in review, so nothing was written: `fugaro orchestrator pause` keeps it from landing", safetext.Field(w.ID))
					case w.Phase == orchestrator.PhaseRunning:
						return p, userErr("%s has started (%s), so nothing was written: `fugaro cancel` stops its run", safetext.Field(w.ID), w.Phase)
					case w.Approved == nil && w.Phase.Startable() && !s.NeedsApproval(w):
						// A split task: its pieces hold the approval, and clearing it ends them.
					case w.Approved == nil && orchestrator.SpentMayRun(s, w):
						// --plan and --backlog take no hold (onlyStops).
						stop := "`hold: true`"
						if o.nodeName() != "" {
							stop = "`work_item_cancel`"
						}
						return p, userErr("%s has spent its approval, so nothing was written; a run may still start under it: patch it with %s to stop that", safetext.Field(w.ID), stop)
					case w.Approved == nil:
						return p, userErr("%s has no approval to take back: nothing was written", safetext.Field(w.ID))
					}
					off := true
					p.Ops = append(p.Ops, orchestrator.Op{Op: orchestrator.OpWorkItemUpsert,
						WorkItem: &orchestrator.WorkItemOp{ID: w.ID, ClearApproval: &off}})
				}
				return p, nil
			}
			o.report = func(out io.Writer, _ *orchestratorTarget, _ orchestrator.State) {
				for _, id := range ids {
					fmt.Fprintf(out, "%s is no longer approved\n", safetext.Field(id))
				}
			}
			return applyOrchestratorPatch(cmd, &o, orchestrator.Patch{})
		},
	}
	addApprovalFlags(cmd, &o)
	return cmd
}

func addApprovalFlags(cmd *cobra.Command, o *orchestratorPatchOptions) {
	f := cmd.Flags()
	addOrchestratorNameFlag(cmd, &o.name)
	f.StringVar(&o.plan, "plan", "", "act on items of one imported plan, named by the plan's folder under `docs/`")
	f.BoolVar(&o.backlog, "backlog", false, "act on items of the standing backlog")
	f.BoolVar(&o.json, "json", false, "print machine-readable output")
	addCloudFlags(cmd, &o.cloudOptions)
}

func uniqueIDs(args []string) []string {
	var ids []string
	for _, id := range args {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// nodeName is the node the flags chose, "" for the state's.
func (o *orchestratorPatchOptions) nodeName() string {
	if o.backlog {
		return orchestrator.BacklogNode
	}
	return o.plan
}

// namedItems is the items of s the command was given, each one unfinished.
func (o *orchestratorPatchOptions) namedItems(s orchestrator.State, ids []string) ([]orchestrator.WorkItem, error) {
	items := make([]orchestrator.WorkItem, 0, len(ids))
	for _, id := range ids {
		w, ok := s.Item(id)
		if !ok {
			return nil, userErr("no item %s here, so nothing was written: `%s` lists the waiting ones", safetext.Field(id), o.approveCommand(o.name, o.nodeName()))
		}
		if w.Phase.Done() {
			return nil, userErr("%s is %s, so nothing was written", safetext.Field(id), w.Phase)
		}
		items = append(items, w)
	}
	return items, nil
}

// approveCommand is the line that approves ids in one node of an orchestrator,
// or lists what waits when there is none. node is a ShardName, "" for the state's.
// It repeats the flags that selected the project: a backlog id is a date and a
// number, so without them the line could approve another project's item.
func (o cloudOptions) approveCommand(name, node string, ids ...string) string {
	c := "fugaro orchestrator approve"
	for _, id := range ids {
		c += " " + safetext.Field(id)
	}
	switch node {
	case "", orchestrator.ShardName(orchestrator.ShardState):
	case orchestrator.BacklogNode:
		c += " --backlog"
	default:
		c += " --plan " + safetext.Field(node)
	}
	if name != "" {
		c += " --name " + name
	}
	return c + o.flagsGiven()
}

// flagsGiven is the flags that selected the project, for a printed command.
func (o cloudOptions) flagsGiven() string {
	c := ""
	for _, f := range [][2]string{{"--project", o.project}, {"--config", o.config}, {"--gcp-project", o.gcpProject}} {
		if f[1] != "" {
			c += " " + f[0] + " " + shellword.Quote(safetext.OneLine(f[1]))
		}
	}
	return c
}

// approvalWaits answers what an item of shown waits for, by the daemon's own rule.
// The other nodes are read only when an item names one; a failed read leaves
// what it would have settled as waited for, as it does in the daemon.
func approvalWaits(ctx context.Context, t *orchestratorTarget, shown ...orchestrator.State) func(orchestrator.State, orchestrator.WorkItem) []string {
	nodes := []orchestrator.State{{AgentID: t.id}}
	if slices.ContainsFunc(shown, func(s orchestrator.State) bool {
		return slices.ContainsFunc(s.WorkItems, func(w orchestrator.WorkItem) bool {
			return slices.ContainsFunc(w.DependsOn, func(dep string) bool { return strings.Contains(dep, "/") })
		})
	}) {
		if st, err := orchestrator.ReadShard(ctx, t.db, t.id, orchestrator.RoleOrchestrator, orchestrator.ShardState); err == nil {
			nodes[0] = st
		}
		others, _ := orchestratorBriefNodes(ctx, t.db, t.id)
		for _, n := range others {
			nodes = append(nodes, n.State)
		}
	}
	return orchestrator.WaitsFor(ctx, orchestrator.CrossShards{DB: t.db, Role: orchestrator.RoleOrchestrator}, nodes)
}

// printApprovalItem is an item's title, repository and what holds its start.
func printApprovalItem(out io.Writer, s orchestrator.State, w orchestrator.WorkItem, needs []string) {
	fmt.Fprintf(out, "%s: %s\n  %s, %s", safetext.Field(w.ID), safetext.OneLine(w.Title), safetext.Field(w.Repo), w.Phase)
	if len(needs) > 0 {
		fmt.Fprintf(out, ", waits for %s", safetext.OneLine(strings.Join(needs, ", ")))
	}
	if s.Holds(w.ID) {
		fmt.Fprint(out, ", held")
	}
	fmt.Fprintln(out)
}

func (o cloudOptions) approvalItem(w orchestrator.WorkItem, needs []string, name, node string) orchestratorApprovalItem {
	it := orchestratorApprovalItem{ID: w.ID, Node: node, Title: w.Title, Repo: w.Repo, Phase: string(w.Phase),
		Digest: string(orchestrator.SpecDigest(w)), WaitsFor: needs, Command: o.approveCommand(name, node, w.ID)}
	if w.Approved != nil {
		it.ApprovedBy = w.Approved.By
	}
	return it
}

// listApprovals prints the items waiting for an approval: of the named node, or
// of every one.
func listApprovals(cmd *cobra.Command, o *orchestratorPatchOptions) error {
	ctx := cmd.Context()
	shard, err := flagShard(cmd, o.plan, o.backlog)
	if err != nil {
		return err
	}
	t, err := openOrchestratorShard(ctx, o.cloudOptions, shard, o.name)
	if err != nil {
		return err
	}
	s, _, err := t.node.Load(ctx)
	if err != nil {
		return dbErr(t.lc, err, false)
	}
	nodes := []orchestrator.NodeBrief{{Name: orchestrator.ShardName(shard), State: s}}
	if shard == orchestrator.ShardState {
		others, err := orchestratorBriefNodes(ctx, t.db, t.id)
		if err != nil {
			return dbErr(t.lc, err, false)
		}
		nodes = append(nodes, others...)
	}
	states := make([]orchestrator.State, len(nodes))
	for i, n := range nodes {
		states[i] = n.State
	}
	waits := approvalWaits(ctx, t, states...)
	mine := personNames(ctx, t.lc)
	doc := orchestratorApprovalsDoc{Version: orchestratorOutputVersion, Kind: "approvals", ID: t.id, Items: []orchestratorApprovalItem{}}
	var text strings.Builder
	for _, n := range nodes {
		for _, w := range n.State.WorkItems {
			// A teammate's approval starts nothing in this queue. The backlog is
			// everybody's, and that teammate's own daemon starts the item there.
			theirs := w.Approved != nil && w.Phase.Startable() && n.Name != orchestrator.BacklogNode && !isOneOf(mine, w.Approved.By)
			if !n.State.NeedsApproval(w) && !theirs {
				continue
			}
			needs := waits(n.State, w)
			doc.Items = append(doc.Items, o.approvalItem(w, needs, o.name, n.Name))
			printApprovalItem(&text, n.State, w, needs)
			if theirs {
				fmt.Fprintf(&text, "  approved by %s, whose daemon does not work this queue\n", safetext.Field(w.Approved.By))
			}
			if w.Note != "" {
				fmt.Fprintf(&text, "  note: %s\n", safetext.OneLine(w.Note))
			}
			fmt.Fprintf(&text, "  %s\n", o.approveCommand(o.name, n.Name, w.ID))
		}
	}
	out := cmd.OutOrStdout()
	if o.json {
		return writeJSON(out, doc)
	}
	if len(doc.Items) == 0 {
		fmt.Fprintln(out, "no item waits for approval")
		return nil
	}
	fmt.Fprintf(out, "%d %s for approval:\n%s", len(doc.Items), plural(len(doc.Items), "item waits", "items wait"), text.String())
	return nil
}

// previewApproval prints what an approval of ids would cover, and writes nothing.
func previewApproval(cmd *cobra.Command, o *orchestratorPatchOptions, ids []string) error {
	ctx := cmd.Context()
	shard, err := flagShard(cmd, o.plan, o.backlog)
	if err != nil {
		return err
	}
	t, err := openOrchestratorShard(ctx, o.cloudOptions, shard, o.name)
	if err != nil {
		return err
	}
	s, _, err := t.node.Load(ctx)
	if err != nil {
		return dbErr(t.lc, err, false)
	}
	items, err := o.namedItems(s, ids)
	if err != nil {
		return err
	}
	for _, w := range items {
		if err := orchestrator.Approvable(s, w); err != nil {
			return userErr("%v: nothing was written", err)
		}
	}
	doc := orchestratorApprovalsDoc{Version: orchestratorOutputVersion, Kind: "approvals", ID: t.id}
	var text strings.Builder
	waits := approvalWaits(ctx, t, s)
	for _, w := range items {
		brief, err := wholeBrief(ctx, t.lc, w)
		if err != nil {
			return err
		}
		it := o.approvalItem(w, waits(s, w), o.name, orchestrator.ShardName(shard))
		it.Brief = brief
		printApprovalItem(&text, s, w, it.WaitsFor)
		fmt.Fprintln(&text, orchestrator.Fenced(brief, len(brief)))
		if w.External != "" {
			issue, err := issueForApproval(ctx, w)
			if err != nil {
				return err
			}
			it.Issue = &issue
			text.WriteString(issueFenceText(w.External, issue, w.BodySHA256))
		}
		doc.Items = append(doc.Items, it)
	}
	if o.json {
		return writeJSON(cmd.OutOrStdout(), doc)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%snothing was approved: drop --dry-run to approve\n", text.String())
	return nil
}

// wholeBrief is an item's brief, read from the runs bucket where the item
// carries only its start.
func wholeBrief(ctx context.Context, lc *localcfg.Config, w orchestrator.WorkItem) (string, error) {
	if w.BriefSHA256 == "" {
		return w.Brief, nil
	}
	env, err := openCloudFor(ctx, lc)
	if err != nil {
		return "", err
	}
	defer env.Close()
	brief, err := readBrief(ctx, env.bucket, w.BriefSHA256)
	if errors.Is(err, errBriefGone) {
		return "", userErr("%s: %v: write it again with fugaro orchestrator patch", safetext.Field(w.ID), err)
	} else if err != nil {
		return "", remote(err)
	}
	return brief, nil
}

// personNames are the names an approval of this person may carry.
func personNames(ctx context.Context, lc *localcfg.Config) []string {
	names := localNames(ctx, lc)
	if me, err := authenticatedUser(ctx, lc); err == nil {
		names = append(names, me)
	}
	return names
}

func isOneOf(names []string, by string) bool {
	return slices.ContainsFunc(names, func(me string) bool { return strings.EqualFold(me, by) })
}

// approvalHints is a line per item of s that waits for an approval, with the
// command that gives it.
func (o cloudOptions) approvalHints(s orchestrator.State, name, node string) string {
	var b strings.Builder
	n := 0
	for _, w := range s.WorkItems {
		if s.NeedsApproval(w) {
			n++
			fmt.Fprintf(&b, "%s waits for approval: %s\n", safetext.Field(w.ID), o.approveCommand(name, node, w.ID))
		}
	}
	if n > maxApprovalHints {
		return fmt.Sprintf("%d items wait for approval: %s\n", n, o.approveCommand(name, node))
	}
	return b.String()
}
