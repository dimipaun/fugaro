package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/tier"
)

// `fugaro orchestrator submit`, `pause`, `resume` and `land`: one write each on
// one item, whichever node carries it. None of them waits for the daemon.

// orchestratorTaskDoc is what the four print with --json.
type orchestratorTaskDoc struct {
	Version  int    `json:"version"`
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Action   string `json:"action"`
	Item     string `json:"item"`
	Node     string `json:"node"`
	Phase    string `json:"phase"`
	Approved bool   `json:"approved"`
	Held     bool   `json:"held"`
	// Changed is false where the item was already so, or already submitted.
	Changed bool `json:"changed"`
	// PullRequest and HeadSHA are what the word to land is for. Gate and Reason
	// are the landing gate's answer, absent where it could not be read.
	PullRequest int    `json:"pull_request,omitempty"`
	HeadSHA     string `json:"head_sha,omitempty"`
	Gate        string `json:"gate,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// phaseArchived is the phase the document gives an item that left the work list.
const phaseArchived = "archived"

func taskDoc(t *orchestratorTarget, action string, s orchestrator.State, w orchestrator.WorkItem, changed bool) orchestratorTaskDoc {
	return orchestratorTaskDoc{Version: orchestratorOutputVersion, Kind: "task", ID: t.id, Action: action, Item: w.ID,
		Node: orchestrator.ShardName(t.node.Shard()), Phase: string(w.Phase), Approved: !s.NeedsApproval(w) && w.ApprovedBy() != "",
		Held: s.Holds(w.ID), Changed: changed}
}

func (o *orchestratorPatchOptions) printTask(out io.Writer, doc orchestratorTaskDoc, text string) error {
	if o.json {
		return writeJSON(out, doc)
	}
	_, err := fmt.Fprint(out, text)
	return err
}

// openTask finds the one item name names, by its id or its plan task: in the node
// the flags chose, or in any node of the orchestrator.
func (o *orchestratorPatchOptions) openTask(cmd *cobra.Command, name string) (*orchestratorTarget, string, error) {
	ctx := cmd.Context()
	shard, err := flagShard(cmd, o.plan, o.backlog)
	if err != nil {
		return nil, "", err
	}
	t, err := openOrchestratorShard(ctx, o.cloudOptions, shard, o.name)
	if err != nil {
		return nil, "", err
	}
	if err := requireOwnBudgetDB(ctx, t.lc, t.db, "nothing was written"); err != nil {
		return nil, "", err
	}
	shards := []orchestrator.Shard{shard}
	if shard == orchestrator.ShardState {
		plans, err := orchestrator.PlanNames(ctx, t.db, t.id)
		if err != nil {
			return nil, "", dbErr(t.lc, err, false)
		}
		for _, plan := range plans {
			shards = append(shards, orchestrator.PlanShard(plan))
		}
		shards = append(shards, orchestrator.ShardBacklog)
	}
	var id string
	var in, unread []string
	var unreadErr error
	for _, sh := range shards {
		s, err := orchestrator.ReadShard(ctx, t.db, t.id, orchestrator.RoleOrchestrator, sh)
		if err != nil {
			unread, unreadErr = append(unread, orchestrator.ShardName(sh)), cmp.Or(unreadErr, err)
			continue
		}
		if w, ok := orchestrator.FindItem(s.WorkItems, name); ok {
			id, in, shard = w.ID, append(in, orchestrator.ShardName(sh)), sh
		}
	}
	switch {
	case len(in) == 0 && unreadErr != nil:
		return nil, "", dbErr(t.lc, fmt.Errorf("no item %s in what could be read, and %s could not be: %w", safetext.Field(name), safetext.OneLine(strings.Join(unread, ", ")), unreadErr), false)
	case len(in) == 0:
		return nil, "", userErr("no item %s here: nothing was written", safetext.Field(name))
	case len(in) > 1:
		return nil, "", userErr("%s is in %s: name one with --plan or --backlog", safetext.Field(name), safetext.OneLine(strings.Join(in, ", ")))
	}
	t.node, err = orchestratorNodeShard(t.db, t.id, shard)
	return t, id, err
}

// writeTask lands what build makes of the node as it is, and builds again where
// the node moved meanwhile. No op is no write. said is the log's line.
func (t *orchestratorTarget) writeTask(cmd *cobra.Command, id, action, said string, actor orchestrator.Actor,
	build func(orchestrator.State, *orchestrator.Actor) ([]orchestrator.Op, error)) (orchestrator.State, bool, error) {
	ctx := cmd.Context()
	for range setAttempts {
		s, etag, err := t.node.Load(ctx)
		if err != nil {
			return s, false, dbErr(t.lc, err, false)
		}
		now, ok := t.db.ServerNow()
		if !ok {
			return s, false, userErr("the database answered without its clock, so nothing was written: run the command again")
		}
		actor.Now = now
		ops, err := build(s, &actor)
		if err != nil || len(ops) == 0 {
			return s, false, err
		}
		next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: ops}, actor)
		if err != nil {
			return s, false, userErr("%v: nothing was written", err)
		}
		if err := t.node.Save(ctx, next, etag); errors.Is(err, orchestrator.ErrStateMoved) {
			continue
		} else if err != nil {
			return s, false, dbErr(t.lc, err, true)
		}
		transition := fmt.Sprintf("%s-r%d-%d", action, next.Rev, now.UnixMilli())
		if action == submittedOnce {
			transition = action
		}
		appendAudit(ctx, t.db, t.id, append(orchestrator.ChangeEntries(t.node.Path(), s, next, orchestrator.ActorPerson), orchestrator.Entry{
			Subject: id, Actor: orchestrator.ActorPerson, Text: said,
			// Each node counts its own revisions, so the time keeps two nodes' apart.
			Transition: transition}), cmd.ErrOrStderr())
		return next, true, nil
	}
	return orchestrator.State{}, false, userErr("the orchestrator's state kept moving, so nothing was written: run the command again")
}

func newOrchestratorSubmitCmd() *cobra.Command {
	var o orchestratorPatchOptions
	var repo string
	cmd := &cobra.Command{
		Use:   "submit <brief-file>",
		Short: "Hand a task to the orchestrator",
		Long: "File a brief in the project's backlog and approve it in your name, so a running\n" +
			"orchestrator starts it. It waits for nothing: the item's id is what the other\n" +
			"commands take.\n\n" +
			"The brief's first line is `# Task: <title>`. One brief for one repository is one\n" +
			"item: submitting it again starts nothing and prints where the first one stands.\n" +
			"Change the brief to run a finished task again. It runs the recipe the\n" +
			"repository's fugaro.yaml names.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runOrchestratorSubmit(cmd, &o, repo, args[0]) },
	}
	f := cmd.Flags()
	f.StringVar(&repo, "repo", "", "the repository the task is for, as owner/name (default: this checkout's origin)")
	f.BoolVar(&o.json, "json", false, "print machine-readable output")
	addCloudFlags(cmd, &o.cloudOptions)
	return cmd
}

func runOrchestratorSubmit(cmd *cobra.Command, o *orchestratorPatchOptions, repo, file string) error {
	ctx := cmd.Context()
	brief, err := readBriefFile(file)
	if err != nil {
		return err
	}
	line, _, _ := strings.Cut(brief.brief, "\n")
	title, marked := strings.CutPrefix(line, "# Task:")
	title = strings.TrimSpace(title)
	if !marked {
		return userErr("the brief has no title: start it with `# Task: <title>`")
	} else if problem := task.TitleProblem(title); problem != "" {
		return userErr("the brief's title %s: fix its `# Task:` line", problem)
	}
	if repo == "" {
		if repo, err = checkoutRepo(ctx, "."); err != nil {
			return userErr("this folder has no origin to take the repository from: pass --repo owner/name")
		}
	}
	if repo, err = repoArg(ctx, o.cloudOptions, repo); err != nil {
		return err
	}
	if repo, err = task.CanonicalRepo(repo); err != nil {
		return userErr("%v", err)
	}
	// The backlog is the project's, so the same brief from two people is one item too.
	t, err := openOrchestratorShard(ctx, o.cloudOptions, orchestrator.ShardBacklog, "")
	if err != nil {
		return err
	}
	if err := requireOwnBudgetDB(ctx, t.lc, t.db, "nothing was written"); err != nil {
		return err
	}
	id := submittedID(repo, cmp.Or(brief.long, brief.brief))
	ended, recipeName := "", ""
	s, wrote, err := t.writeTask(cmd, id, submittedOnce, "submitted", orchestrator.Actor{Class: orchestrator.Session},
		func(s orchestrator.State, actor *orchestrator.Actor) ([]orchestrator.Op, error) {
			if i := slices.IndexFunc(s.Archived, func(a orchestrator.Archived) bool { return a.ID == id }); i >= 0 {
				ended = s.Archived[i].Outcome
				return nil, nil
			}
			if _, ok := s.Item(id); ok {
				return nil, nil
			}
			// A full backlog drops ended items after a day; the log keeps them.
			if was, err := orchestrator.Logged(ctx, t.db, t.id, id, submittedOnce); err != nil {
				return nil, dbErr(t.lc, err, false)
			} else if was {
				ended = "no longer kept"
				return nil, nil
			}
			if actor.Name == "" {
				me, err := authenticatedUser(ctx, t.lc)
				if err != nil {
					return nil, userErr("nothing was submitted: an approval needs your name, and it could not be read: %v", err)
				}
				actor.Name, actor.RunsPerTask = me, publishedRunsPerTask(ctx, t.lc)
				if err := storeLongBrief(ctx, t.lc, brief); err != nil {
					return nil, err
				}
				recipeName = filedRecipe(ctx, t.lc, repo, cmd.ErrOrStderr())
			}
			tierName := string(tier.Medium)
			file := &orchestrator.WorkItemOp{ID: id, Title: &title, Repo: &repo, Recipe: &recipeName, RigorTier: &tierName, Brief: &brief.brief}
			if brief.sha256 != "" {
				file.BriefSHA256 = &brief.sha256
			}
			ops := []orchestrator.Op{{Op: orchestrator.OpWorkItemUpsert, WorkItem: file}}
			// The approval binds the item as the state stores it, so it is built first.
			filed, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: ops}, *actor)
			if err != nil {
				return nil, userErr("%v: nothing was written", err)
			}
			w, _ := filed.Item(id)
			return append(ops, orchestrator.Op{Op: orchestrator.OpWorkItemApprove,
				Approve: &orchestrator.ApproveOp{ID: id, SpecDigest: orchestrator.SpecDigest(w)}}), nil
		})
	if err != nil {
		return err
	}
	w, found := s.Item(id)
	if !found {
		w = orchestrator.WorkItem{ID: id, Phase: phaseArchived}
	}
	doc := taskDoc(t, "submit", s, w, wrote)
	var text string
	switch {
	case wrote:
		text = fmt.Sprintf("%s is queued and approved: %s\n", id, safetext.OneLine(w.Title))
	case !found:
		text = fmt.Sprintf("%s was already submitted and has ended (%s): change the brief to run it again\n", id, safetext.OneLine(ended))
	case w.Phase.Done():
		text = fmt.Sprintf("%s was already submitted and is %s: change the brief to run it again\n", id, w.Phase)
	default:
		text = fmt.Sprintf("%s was already submitted: it is %s%s\n", id, w.Phase, taskStanding(s, w))
		if s.NeedsApproval(w) {
			text += o.approvalLine(w.ID, orchestrator.BacklogNode)
		}
	}
	return o.printTask(cmd.OutOrStdout(), doc, text)
}

// submittedOnce is the log's transition for a submitted item. It names no
// revision, so the item's one line can be looked up by its ID.
const submittedOnce = "submitted"

// filedRecipe is the recipe a new item of repo runs: its fugaro.yaml's
// agent.recipe, or the default, which an item has to name.
func filedRecipe(ctx context.Context, lc *localcfg.Config, repo string, warn io.Writer) string {
	cfg := checkoutConfig(ctx, repo)
	if cfg == nil {
		env, err := openCloudFor(ctx, lc)
		if err == nil {
			defer env.Close()
			base, _ := launchBaseBranch(ctx, env, repo)
			cfg, err = env.launchDocumentAtTheRef(ctx, &task.Spec{Repo: repo, Ref: base})
		}
		if err != nil {
			fmt.Fprintf(warn, "the fugaro.yaml of %s could not be read, so the item runs the default recipe\n", safetext.Field(repo))
		}
	}
	if cfg != nil && cfg.Agent.Recipe != "" {
		return cfg.Agent.Recipe
	}
	return recipe.DefaultName
}

// submittedID is the key of one brief for one repository, whose host may spell
// its name in any case.
func submittedID(repo, brief string) string {
	return "task-" + briefSHA256(strings.ToLower(repo) + "\n" + brief)[:16]
}

func storeLongBrief(ctx context.Context, lc *localcfg.Config, brief itemBrief) error {
	if brief.long == "" {
		return nil
	}
	env, err := openCloudFor(ctx, lc)
	if err != nil {
		return err
	}
	defer env.Close()
	return storeBriefs(ctx, env.bucket, []itemBrief{brief})
}

func taskStanding(s orchestrator.State, w orchestrator.WorkItem) string {
	said := ", not approved"
	if by := w.ApprovedBy(); by != "" && !s.NeedsApproval(w) {
		said = ", approved by " + safetext.Field(by)
	}
	if s.Holds(w.ID) {
		said += ", paused"
	}
	return said
}

func (o *orchestratorPatchOptions) approvalLine(id, node string) string {
	return "it waits for approval: " + o.approveCommand(o.name, node, id) + "\n"
}

func newOrchestratorPauseCmd() *cobra.Command {
	return newOrchestratorHoldCmd(true, &cobra.Command{
		Use:   "pause <item>",
		Short: "Start nothing more for one item until it is resumed",
		Long: "Pause one item, in any node: the orchestrator starts no run for it and does not\n" +
			"land its pull request, even where a person said to land it. Its approval stands.\n" +
			"A run that is going goes on: `fugaro cancel` stops it.",
	})
}

func newOrchestratorResumeCmd() *cobra.Command {
	return newOrchestratorHoldCmd(false, &cobra.Command{
		Use:   "resume <item>",
		Short: "Let a paused item go on",
		Long: "Release one paused item, in any node. The approval it had still stands, and a\n" +
			"landing a person already gave the word for goes on.",
	})
}

func newOrchestratorHoldCmd(hold bool, cmd *cobra.Command) *cobra.Command {
	var o orchestratorPatchOptions
	action, now := "resume", "resumed"
	if hold {
		action, now = "pause", "paused"
	}
	cmd.Args = cobra.ExactArgs(1)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		t, id, err := o.openTask(cmd, args[0])
		if err != nil {
			return err
		}
		s, wrote, err := t.writeTask(cmd, id, now, now, orchestrator.Actor{Class: orchestrator.Session},
			func(s orchestrator.State, _ *orchestrator.Actor) ([]orchestrator.Op, error) {
				w, err := unfinishedTask(s, id)
				if err != nil || s.Holds(w.ID) == hold {
					return nil, err
				}
				if _, own := s.Facts[orchestrator.HoldFactKey(w.ID)]; !hold && !own {
					return nil, userErr("%s is paused with %s, the task it is a piece of: resume that one", safetext.Field(id), safetext.Field(w.SplitFrom))
				}
				return []orchestrator.Op{{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{ID: id, Hold: &hold}}}, nil
			})
		if err != nil {
			return err
		}
		w, _ := s.Item(id)
		doc := taskDoc(t, action, s, w, wrote)
		text := safetext.Field(id) + " is " + now + "\n"
		switch {
		case !wrote && hold:
			text = safetext.Field(id) + " was already paused\n"
		case !wrote:
			text = safetext.Field(id) + " is not paused\n"
		case !hold && s.Holds(id):
			text = fmt.Sprintf("%s is still paused with %s, the task it is a piece of: resume that one too\n", safetext.Field(id), safetext.Field(w.SplitFrom))
		}
		if hold {
			for _, it := range s.Intents {
				if orchestrator.IntentItem(it.ID) == id && it.Outcome == "" && it.Kind != orchestrator.IntentLand {
					text += "its run goes on: `fugaro cancel " + it.RunID + "` stops it\n"
				}
			}
		} else if s.NeedsApproval(w) {
			text += o.approvalLine(id, doc.Node)
		}
		return o.printTask(cmd.OutOrStdout(), doc, text)
	}
	addApprovalFlags(cmd, &o)
	return cmd
}

func unfinishedTask(s orchestrator.State, id string) (orchestrator.WorkItem, error) {
	w, ok := s.Item(id)
	if !ok {
		return w, userErr("no item %s here: nothing was written", safetext.Field(id))
	}
	if w.Phase.Done() {
		return w, userErr("%s is %s: nothing was written", safetext.Field(id), w.Phase)
	}
	return w, nil
}

// landPRRead names land's read of the pull request in a refusal.
const landPRRead = "the pull request to land is read"

// openLandProvider opens the host as the person who says the word. Tests set it.
var openLandProvider = func(env *cloudEnv) gitprov.Opener {
	return func(ctx context.Context, kind, repo string) (gitprov.Provider, []string, error) {
		p, err := serviceReadProvider(ctx, env, kind, repo, landPRRead)
		return p, nil, err
	}
}

func newOrchestratorLandCmd() *cobra.Command {
	var o orchestratorPatchOptions
	cmd := &cobra.Command{
		Use:   "land <item>",
		Short: "Say that an item's pull request may land",
		Long: "Give your word to land one item's pull request, in any node: where the landing\n" +
			"policy is `manual`, or the pull request waits for you. Under every policy, one that\n" +
			"changes agent instructions, fugaro.yaml, .fugaro/, CI files, CODEOWNERS or\n" +
			"SECURITY.md does, and so does one whose rigor is critical. The word is for the commit the pull request is at now, and a\n" +
			"later commit voids it. Every other gate still applies: the orchestrator merges\n" +
			"once they pass, and this prints what it waits for.\n\n" +
			"Only a person gives it: a coding agent's session is refused, here and in\n" +
			"`fugaro orchestrator patch`. `fugaro orchestrator pause` holds the landing.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runOrchestratorLand(cmd, &o, args[0]) },
	}
	addApprovalFlags(cmd, &o)
	return cmd
}

func runOrchestratorLand(cmd *cobra.Command, o *orchestratorPatchOptions, name string) error {
	ctx := cmd.Context()
	if m := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); m != "" {
		return userErr("only a person says when to land, and %s marks an agent's session: run it in your own terminal", m)
	}
	t, id, err := o.openTask(cmd, name)
	if err != nil {
		return err
	}
	s, _, err := t.node.Load(ctx)
	if err != nil {
		return dbErr(t.lc, err, false)
	}
	w, err := landableTask(s, id)
	if err != nil {
		return err
	}
	me, err := authenticatedUser(ctx, t.lc)
	if err != nil {
		return userErr("nothing was written: your name is recorded with the word to land, and it could not be read: %v", err)
	}
	env, err := openCloudFor(ctx, t.lc)
	if err != nil {
		return err
	}
	defer env.Close()
	host := &orchestratorLand{
		orchestratorTriage: &orchestratorTriage{bucket: env.bucket.Bucket, db: t.db, id: t.id, env: env, open: openLandProvider(env),
			opened: map[string]gitprov.Provider{}, warned: map[string]bool{}},
		lc: t.lc, bots: map[string]string{},
		slugOf: func(ctx context.Context, repo string) (string, error) {
			return env.repoSlug(ctx, repo, checkoutOf(ctx, repo))
		},
	}
	run := orchestrator.LandRunID(s, w)
	facts, factsErr := host.LandFacts(ctx, w.Repo, run, orchestrator.TaskPins(s, w.ID)...)
	pr := facts.Read.PR
	switch {
	case pr.Number <= 0 || pr.State == gitprov.PROpen && pr.HeadSHA == "":
		why := cmp.Or(factsErr, facts.ReadErr, error(runstore.ErrNotFound))
		return remote(fmt.Errorf("nothing was written: the pull request of %s could not be read: %w", safetext.Field(id), serviceReadShort(why)))
	case pr.State != gitprov.PROpen:
		return userErr("pull request #%d of %s is %s: nothing was written", pr.Number, safetext.Field(id), pr.State)
	}
	at := fmt.Sprintf("pull request #%d at %s", pr.Number, shortSha(pr.HeadSHA))
	s, _, err = t.writeTask(cmd, id, "land-word", "may land: "+at, orchestrator.Actor{Class: orchestrator.Person, Name: me},
		func(s orchestrator.State, _ *orchestrator.Actor) ([]orchestrator.Op, error) {
			if w, err := landableTask(s, id); err != nil {
				return nil, err
			} else if orchestrator.LandRunID(s, w) != run {
				return nil, userErr("another run has worked on %s meanwhile, so nothing was written: run the command again", safetext.Field(id))
			}
			return []orchestrator.Op{{Op: orchestrator.OpWorkItemLand, Land: &orchestrator.LandOp{ID: id, HeadSHA: pr.HeadSHA}}}, nil
		})
	if err != nil {
		return err
	}
	w, _ = s.Item(id)
	doc := taskDoc(t, "land", s, w, true)
	doc.PullRequest, doc.HeadSHA = pr.Number, pr.HeadSHA
	waits := "It lands once every other gate passes."
	// A check this person may not read is one the daemon may.
	if factsErr == nil && !errors.Is(facts.ReadErr, gitprov.ErrChecksPermission) {
		if verdict, why, ok := landOutlook(ctx, t, host, facts, s, w, run); ok {
			doc.Gate, doc.Reason, waits = string(verdict), why, why
			if verdict == orchestrator.LandNow {
				waits = "Every gate passes: a running orchestrator merges it next."
			}
		}
	}
	return o.printTask(cmd.OutOrStdout(), doc, fmt.Sprintf("%s may land: %s, and no later commit\n%s\n", safetext.Field(id), at, safetext.OneLine(waits)))
}

// landableTask is the item where the word to land can be stored for it.
func landableTask(s orchestrator.State, id string) (orchestrator.WorkItem, error) {
	w, err := unfinishedTask(s, id)
	switch {
	case err != nil:
		return w, err
	case w.Phase != orchestrator.PhaseReview:
		return w, userErr("%s is %s, and only an item in review has a pull request to land: nothing was written", safetext.Field(id), w.Phase)
	case s.SchemaVersion < 10:
		return w, userErr("nothing was written: this project cannot store the word to land yet: run `fugaro update`")
	}
	return w, nil
}

// landOutlook is the landing gate's answer as far as this read knows it; ok is
// false where what stops a landing could not be read.
func landOutlook(ctx context.Context, t *orchestratorTarget, host *orchestratorLand, f orchestrator.LandFacts, s orchestrator.State, w orchestrator.WorkItem, run string) (orchestrator.LandVerdict, string, bool) {
	policy, stopped, err := host.LandStanding(ctx, w.Repo)
	if err != nil {
		return "", "", false
	}
	if stopped != "" {
		return orchestrator.LandWait, "It waits for " + stopped + " to be lifted.", true
	}
	now, _ := t.db.ServerNow()
	// What it depends on in other nodes, by the daemon's own rule.
	cross, unmet := map[string]orchestrator.Phase{}, approvalWaits(ctx, t, s)(s, w)
	for _, dep := range w.DependsOn {
		if strings.Contains(dep, "/") && !slices.Contains(unmet, dep) {
			cross[dep] = orchestrator.PhaseDone
		}
	}
	f.Now, f.Running, f.State, f.ItemID, f.Cross, f.RunID, f.Policy = now, true, s, w.ID, cross, run, policy.Effective()
	verdict, why := orchestrator.LandOutlook(f)
	return verdict, why, true
}
