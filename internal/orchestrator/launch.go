package orchestrator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// ClaimTTL is how long an attempt whose run has reported nothing is left alone
// before recovery acts on it: the same ten minutes internal/runstore gives a
// launch claim, and the window O8's launcher takes a stale claim over after.
// The package carries its own number because it imports no launch machinery —
// a plan is as pure as the state it is made of.
const ClaimTTL = 10 * time.Minute

// Spec is what a launch starts from: the declarative half of a work item,
// which is the half a person approves.
type Spec struct {
	ItemID    string
	Title     string
	Repo      string
	Recipe    string
	RigorTier string
	Brief     string
	// BriefSHA256 names the whole brief where Brief is its summary
	// (WorkItem.BriefSHA256): a launcher reads the text and holds it to this.
	BriefSHA256 string
	// PlanTask is the node of a plan the item stands for (WorkItem.PlanTask),
	// and External the ticket it came from outside Fugaro with
	// (WorkItem.External). Both are carried here rather than read by the
	// launcher off the state, and both are digested with the declaration, so
	// what a launcher is handed is still the spec a person approved: the
	// launcher writes them out as the run's own record — the plan task in
	// task.json and launch.json, where `plan status` and the `--plan-task`
	// duplicate refusal read it (F38), and the external id in task.json,
	// which the run's pull request builds its `Fixes` line from (B5,
	// D2727).
	PlanTask string
	External string
	// BodySHA256 is the hash of the ticket's body as the item was approved over
	// it (WorkItem.BodySHA256, D2720). An item that came from an issue carries
	// the hash and never the body, so this is what a launcher reads the issue
	// back against before it builds the run's brief from the text: a body that
	// hashes to something else is not what the person approved, and nothing
	// launches under that approval (internal/cli's briefFor, B9).
	//
	// It travels with the spec rather than being read by the launcher off the
	// node for External's reason: the launcher is handed the spec a person
	// approved and asks the state for nothing. It is a digest and not a
	// credential, and SpecDigest already digests the item's own field of the
	// same name, so an issue edited between the approval and the launch is a
	// digest mismatch and never a spec the launcher silently launched.
	BodySHA256 string
	// Context is what the attempt's launch pinned (Intent.Context) and not the
	// item's own entries, which name refs and items a run cannot read.
	Context []string
	// Publish is the item's own list of publications.
	Publish []string
	// PublicationInputs is what the attempt's launch pinned for the item's
	// publications_from.
	PublicationInputs []PublicationInput
	// PR and ReleaseBump are the attempt's intent's: PR is set on a retry that
	// continues a pull request and on a bump, ReleaseBump on a bump alone.
	PR          int
	ReleaseBump []ReleaseBump
	// Kind, Engine, Base and TaskDigest are the intent's too (schema 10). With a
	// TaskDigest a launcher starts the stored task of that digest and builds none.
	Kind       IntentKind
	Engine     string
	Base       string
	TaskDigest Digest
	// JustStored is set on the start that follows the commit of a task stored in
	// the same step: its checks were just passed. A re-issue never carries it.
	JustStored bool
	// Findings is a move's, and only the launch that stores the task has it: no
	// intent records it, so a re-issue starts the stored task.
	Findings MoveFindings
	// SplitFrom is the item this one is a piece of, and Parent that item: what a
	// person approved is its brief, and the piece's own text is a model's.
	SplitFrom string
	Parent    *Spec
	// Reviews is the run whose work a review judges. Only the launch that stores
	// the review's task has it.
	Reviews string
	// MoveBrief is a judge run's brief, which is stored with its task in the same way.
	MoveBrief []byte
}

// SpecOf is the launch spec of a work item. It reads the item's own fields and
// nothing beside them, and SpecDigest reads the item, so what a launcher is
// asked to start is the spec that was approved or nothing at all.
func SpecOf(w WorkItem) Spec {
	return Spec{
		ItemID:      w.ID,
		Title:       w.Title,
		Repo:        w.Repo,
		Recipe:      w.Recipe,
		RigorTier:   w.RigorTier,
		Brief:       w.Brief,
		BriefSHA256: w.BriefSHA256,
		PlanTask:    w.PlanTask,
		External:    w.External,
		BodySHA256:  w.BodySHA256,
		Publish:     w.Publish,
		SplitFrom:   w.SplitFrom,
	}
}

// attemptSpec is the spec of the attempt runID records: the item's, with what
// that attempt's intent pinned.
func attemptSpec(s State, w WorkItem, runID string) Spec {
	spec := SpecOf(w)
	if it, ok := attemptOf(s, runID); ok && IntentItem(it.ID) == w.ID {
		spec = intentSpec(w, it)
	}
	if p, ok := s.Item(w.SplitFrom); ok {
		parent := SpecOf(p)
		spec.Parent = &parent
	}
	return spec
}

// kindRecipes is the recipe of a kind that does not run the item's own.
var kindRecipes = map[IntentKind]string{
	IntentRebase: RecipeRebase,
	IntentReview: RecipeReview,
	IntentJudge:  RecipeMergeJudge,
}

// intentSpec is the item's spec with what one intent of it pinned.
func intentSpec(w WorkItem, it Intent) Spec {
	spec := SpecOf(w)
	spec.Context, spec.PublicationInputs = it.Context, it.PublicationInputs
	spec.PR, spec.ReleaseBump = it.PR, it.ReleaseBump
	spec.Kind, spec.Engine, spec.Base, spec.TaskDigest = it.Kind, it.Engine, it.Base, it.TaskDigest
	if r := kindRecipes[it.Kind]; r != "" {
		spec.Recipe = r
	}
	return spec
}

// RefPinner is a Launcher that can pin an `@<ref>` context entry of an item of
// itemRepo to the commit it names, as `run --context` does.
type RefPinner interface {
	PinRef(ctx context.Context, itemRepo, repo, ref string) (string, error)
}

// ErrContextPin is an item whose context or publications_from could not be
// pinned: nothing was committed or started, and the cycle goes on without it.
var ErrContextPin = errors.New("orchestrator: a context entry or publication could not be pinned")

// Launcher starts one run for one attempt. It is handed the run id the state
// has already recorded and returns the run id it started; a launcher that
// comes back with another one is refused, because a second run id is a run the
// state knows nothing about (O8 implements this over `fugaro run`; the state
// package imports no command).
type Launcher interface {
	Launch(ctx context.Context, spec Spec, runID string) (string, error)
}

// LaunchChecker is a Launcher that can refuse an attempt before its intent is
// committed (D5416): a *LaunchHeld leaves the item as it was.
type LaunchChecker interface {
	CheckLaunch(ctx context.Context, spec Spec) error
}

// ErrStaleTask is a re-issue refused because what its stored task took from CI
// has changed. Nothing was started; the run ID gets no other task, so the attempt
// needs a new one (renew).
var ErrStaleTask = errors.New("its stored task is out of date")

// StoredTask is the task a launcher stored for a run: its base branch, and the
// digest of its exact bytes (task.Digest).
type StoredTask struct {
	Base   string
	Digest Digest
}

// TaskPreparer is a Launcher that can store an attempt's task without starting
// it, so that the intent names the very task the run starts on. It answers the
// zero StoredTask for a run that already went. Preparing again under one run id
// before its intent names a task is safe: nothing has started on it. It never
// writes the node, which would move under the commit that follows: a refusal
// that has to is a DeferredRefusal.
type TaskPreparer interface {
	PrepareTask(ctx context.Context, spec Spec, runID string) (StoredTask, error)
}

// DeferredRefusal is a refusal to store a task whose launcher writes the item
// itself. Settle makes that write, once the intent is committed, and answers what
// the launch came to.
type DeferredRefusal struct {
	Err    error
	Settle func(context.Context) error
}

func (e *DeferredRefusal) Error() string { return e.Err.Error() }
func (e *DeferredRefusal) Unwrap() error { return e.Err }

// itemWritten is a move's deferred refusal, settled: the launcher wrote the item,
// so the caller's state is behind the node and has to be read again.
type itemWritten struct{ error }

func (e *itemWritten) Unwrap() error { return e.error }

// Run is what a tick's read-only view of the runs knows about one run id.
type Run struct {
	RunID   string
	Started bool
}

// RunView is what a plan reads that the node does not itself hold: the runs
// behind the intents, the follow-up each item was filed from, and what the
// item's own runs have cost. A run that is not in it is one that never started,
// which is the answer recovery acts on; an item it says nothing about is not a
// follow-up, and one it reads no spend for has spent nothing.
//
// It is the daemon that fills it — the run records are its to read (O8) — and
// nothing a run writes is read through it as a decision about an item: a
// follow-up's importance sorts the work and approves none of it (G6, F21), and
// a cost is a figure a person set a ceiling over (G9).
type RunView struct {
	Runs []Run
	// FollowUps is what the daemon read about the follow-up each item settles,
	// by item id (E4, D2040). An item that is not in it is not a follow-up at
	// all — a new work item filed from nothing — and is not one the launcher
	// sorts by findings it never had.
	FollowUps map[string]FollowUp
	// Spend is what each item's own runs have cost and what they may cost, by
	// item id. The ceiling is escalation.cost_ceiling (E3), one figure for the
	// whole installation, and it travels per item because the spend does.
	Spend map[string]LadderSpend
}

// FollowUp is what a plan reads about the follow-up an item was filed from
// (task.Spec.FollowUpOf, E4): how much the findings it settles matter (D2040).
// It is a sorting key and nothing else — an important follow-up is ordered
// ahead of new work and ahead of a minor one, and it approves nothing (G6,
// F21): what a launch starts from is a person's approval over the spec they
// read, and an item nobody approved is one the plan does not hold however
// important it is.
type FollowUp struct {
	// Importance is what the merge judge wrote (D2040), or "" for a follow-up
	// nobody classified. An empty one is not minor: it is no answer, and a
	// reader that has to sort one asks its own rule rather than reading a mark
	// nobody wrote (task.Importance).
	Importance task.Importance
	// Scores are the findings this follow-up settles, as the run that filed it
	// scored them: the rule below reads them where no judge classified the
	// follow-up. They are scores and not finding keys — a key is text, and the
	// rule reads a class and an impact (D2040, G8).
	Scores []rigor.Score
}

// Important reports whether this follow-up is one the launcher orders ahead of
// new work: the important mark, or — for a follow-up nobody classified —
// D2040's deterministic rule over the findings it settles.
func (f FollowUp) Important() bool {
	switch f.Importance {
	case task.ImportanceImportant:
		return true
	case task.ImportanceMinor:
		return false
	}
	if len(f.Scores) == 0 {
		// Nothing to read and no mark: the rule cannot place it, and the strict
		// answer is the one that puts it in front of a person rather than behind
		// new work. It launches nothing either way (G6).
		return true
	}
	return slices.ContainsFunc(f.Scores, importantFinding)
}

// importantFinding is D2040's deterministic rule read at one finding: a
// security or data-loss class, or the top of the impact scale, makes the
// follow-up important. It is the spec's catastrophic finding — rigor's table
// reads the same three clauses as its severity override — stated here because
// the table answers about a rigor mode (rigor.Blocks) and the launcher has
// none: what it reads is what a finding costs if it is never fixed.
//
// A finding the reviewer did not score is important as well. The rule cannot
// place it, and D4's fail-closed reading is the one this repository takes of a
// value it could not read.
func importantFinding(s rigor.Score) bool {
	if s.Class == rigor.Security || s.Class == rigor.DataLoss || s.Impact == 5 {
		return true
	}
	return !s.Scored()
}

// LadderSpend is what one item's ladder runs have cost and what they may cost:
// the sum of the item's own run records, the chain's figure where a chain
// exists (D2038, G9), and escalation.cost_ceiling (E3). Zero for the ceiling is
// no ceiling — a person who set none gets no cost bound — and the ladder's
// counts are what bound it then (D2042).
type LadderSpend struct {
	USD     float64
	Ceiling float64
}

// AtCeiling reports whether the item has spent its ceiling. It is D2042's
// optional extra read at the launch and not only at the decision: a run that
// lands the item at the ceiling stops the next one even where a tick decided
// otherwise on an older read of the records.
func (s LadderSpend) AtCeiling() bool { return s.Ceiling > 0 && s.USD >= s.Ceiling }

// Run returns what the view knows about a run id.
func (v RunView) Run(id string) Run {
	for _, r := range v.Runs {
		if r.RunID == id {
			return r
		}
	}
	return Run{RunID: id}
}

// ActionKind is what a plan decided to do about one item.
type ActionKind string

const (
	// ActionLaunch starts the first attempt under a person's approval.
	ActionLaunch ActionKind = "launch"
	// ActionRetry starts the one further attempt an approval whose attempt
	// failed still covers.
	ActionRetry ActionKind = "retry"
	// ActionLadder starts a run the ladder asked for rather than one a person's
	// approval was waiting on: rung 1's resume of the item's own recipe, which
	// the approval covers whether it still stands or a retry has spent it
	// (D2042, G15). LadderLaunch is what plans one, and the executor that walks
	// the ladder asks for it (E10a): the launcher's own plan holds nothing for
	// such an item, because a person's approval has no attempt left to give it.
	//
	// Nothing starts one in this release. An attempt is declared under a person's
	// standing approval and nothing else (patch.go's commitIntent), which is
	// exactly what a rung 1 resume does not have — a retry spent it, and the item
	// carries the marker in its place — so Starter refuses this kind rather than
	// hand a caller a launch no write can record (LadderLaunch,
	// TestLadderResumeIsRefusedByTheWriteSide).
	ActionLadder ActionKind = "ladder"
	// ActionReissue starts an attempt whose run id is already recorded and
	// whose run never started. It is the same launch, not a second one.
	ActionReissue ActionKind = "reissue"
	// ActionBump follows up an item in review on its pull request, to replace
	// an upstream's prerelease pin. Its Spec carries the PR, ReleaseBump,
	// Context and PublicationInputs the intent records.
	ActionBump ActionKind = "bump"
	// ActionBeside starts a run beside the item's own work: its Spec carries the
	// Kind (a rebase, a review or a judge), the PR, and the Engine and Context
	// where it has any. It is committed only with its task stored.
	ActionBeside ActionKind = "beside"
	// ActionMove starts the run of a picked move (PlanMove). Its Spec carries the
	// Kind, the PR, the Engine and the Findings, and it is committed only with its
	// task stored: an intent without one would start a run that lacks the findings.
	ActionMove ActionKind = "move"
	// ActionAbandon closes an attempt nothing may start.
	ActionAbandon ActionKind = "abandon"
)

// Action is one thing a plan decided: the item, the attempt and the intent it
// is for, and the spec and digest a launch would carry. RunID is set on a
// re-issue, where the run id is the one the state already recorded.
type Action struct {
	Kind       ActionKind
	ItemID     string
	IntentID   string
	Attempt    int
	RunID      string
	Spec       Spec
	Digest     Digest
	ApprovalAt time.Time
	Reason     string
	// Move is an ActionMove's, recorded with its intent.
	Move *LastMove
	// Note is what the item says from its start on, "" for nothing new.
	Note string
}

// Plan is one cycle's decision for one node: the launches and retries the
// state, the view of the runs and the caps allow, in the order planOrder gives
// the items — the important follow-ups first, then everything else as the state
// declares it (D2040). It reads and changes nothing — a plan is a proposal, and
// the tick that carries it out commits each intent before anything starts.
//
// The caps it reads are the counts of the one state it is given, which is the
// whole count of a project that has one node, and so is the pause it refuses
// over. A cycle that works several nodes plans each of them through planNode
// instead, under the counts of all of them (D2743) and the pause of all of them
// (see planNode): a node is never a plan's business beyond its own state.
//
// It hesitates in the only safe direction. Nothing is planned with the kill
// switch on, nothing while the breaker's question stands unanswered on the node
// (a pause a restart may not lift), nothing while the node is over its size cap
// (the intents a count is read against would no longer be the whole record),
// nothing for an item with an attempt that has not reported, nothing for an
// item nobody approved,
// nothing whose spec has changed since the approval, and nothing while a
// dependency is unfinished. What is left is a first attempt under a person's
// approval, or the one retry that approval still covers. None of it is what the
// ladder launches on top (LadderLaunch): a rung's runs are the executor's to
// ask for, and its own bound is not this plan's caps.
func Plan(s State, view RunView, caps Caps, now time.Time) []Action {
	counts := CountsOf(s, now)
	counts.Running -= waitingBumps(view, s)
	actions, _ := planNode(s, view, caps, now, counts, 0, BreakerOpen(s, now), nil, nil)
	return actions
}

// planNode is one node's turn at the plan, under counts and a tally a cycle
// that works several nodes keeps across all of them: counts is every node's
// reading (CountsOfAll) and planned is how many launches the cycle has already
// decided, so a project's nodes spend one allowance between them rather than
// one each (D2743). What comes back is this node's actions and the tally they
// leave behind. The node's own size cap is read over this state and no other,
// so a node over its cap plans nothing while the nodes beside it go on.
//
// paused is the daemon's pause — an unanswered
// question such as the one a workspace's refusal raised (BreakerOpen) —
// and it is not a reading of this node: the question is written to the
// daemon's own node whatever node the run it is about belonged to, so a plan
// node or the backlog would find its own state clean and keep starting work
// through a pause that stands, which is the stop O19 and D2022 (a) exist for.
// What hands it in is the cycle, over every node it works (Tick.Nodes); a
// daemon's own node reads it off the state it plans, which is what Plan does.
//
// held is the claim of every item a cycle has learned another orchestrator
// holds, by claim path (claimKey, D3209), and an item in it is left out before
// the caps are read: it is not this daemon's work, so it must not spend the
// cycle's allowance — a project whose first items are a rival's would otherwise
// spend every cycle on skips and never plan past them. A plan that has learned
// nothing (Plan, which reads no claims) hands nil and plans as it always did.
//
// other is what the cycle resolved this node's cross references to (D3208), and
// nil for a caller that read no other orchestrator: an item depending on one
// then waits, which is the direction a plan that cannot see the far end fails
// in. The reading is of this node's references alone, so a node whose items name
// nobody else is planned exactly as it was before there were references.
func planNode(s State, view RunView, caps Caps, now time.Time, counts Counts, planned int, paused bool, other crossPhases, held map[string]bool) ([]Action, int) {
	if caps.KillSwitch || OverCap(s) || paused {
		return nil, planned
	}
	var actions []Action
	for _, w := range planOrder(s, view) {
		if it, ok := openIntentOf(s, w.ID); ok {
			// A run is in flight or never started, and what is left to decide
			// is that attempt's own recovery. It is not capped: a re-issue
			// starts the attempt that was already committed and counted, so it
			// spends nothing a cap is there to bound. A waiting bump is the
			// exception: it was not counted as running, so it takes a slot.
			if a, ok := recovery(s, view, w, it, now); ok {
				if a.Kind == ActionReissue && caps.notMine(w) != "" {
					continue
				}
				if a.Kind == ActionReissue && it.isBump() {
					if s.Holds(w.ID) || held[claimKey(s.AgentID, w)] || counts.Running+planned+1 > caps.MaxRunning {
						continue
					}
					planned++
				}
				actions = append(actions, a)
			}
			continue
		}
		a, ok := nextAttempt(s, other, w)
		if !ok || caps.notMine(w) != "" {
			continue
		}
		if held[claimKey(s.AgentID, w)] {
			continue
		}
		if !counts.Room(caps, planned) {
			// The caps bound the cycle's whole list, so an item that does not
			// fit is passed over rather than being planned past them — and the
			// items after it still get their own recovery.
			continue
		}
		actions = append(actions, a)
		planned++
	}
	return actions, planned
}

// planOrder is the items a plan considers, in the order it considers them: the
// important follow-ups first, then everything else, each group in the order the
// state declares its items. Importance is the one thing that reorders work
// (D2040), and with the cycle's caps binding, the room a plan has goes to the
// work that matters most rather than to whichever item the state lists first.
// Nothing else about a reading of importance reaches a plan: it is a sorting
// key, and it approves nothing (G6).
func planOrder(s State, view RunView) []WorkItem {
	items := slices.Clone(s.WorkItems)
	slices.SortStableFunc(items, func(a, b WorkItem) int {
		return importanceRank(view, a) - importanceRank(view, b)
	})
	return items
}

// importanceRank is an item's place in that order: 0 for an important
// follow-up, 1 for everything else — new work, a minor follow-up, and an item
// the view says nothing about. A rank rather than a comparison, so the sort
// stays stable and two items of one rank keep the order the state declares
// them in, which is a person's own.
//
// An item the view does not carry is not a follow-up at all, and its reading is
// never asked: the zero FollowUp a missing entry would hand back is the value
// an unclassified follow-up carries, so reading it would make every new work
// item an important finding nobody filed (E4).
func importanceRank(view RunView, w WorkItem) int {
	f, ok := view.FollowUps[w.ID]
	if ok && f.Important() {
		return 0
	}
	return 1
}

// Queue is the work waiting for a person: the items no approval covers and
// whose phase an attempt starts from — the items nothing may start for want of
// somebody's go — in the order a launcher takes work, the important follow-ups
// first. It is what a message to a person, or a list they read, is built from,
// and it decides nothing: what comes back is an order to put in front of them.
//
// No item in it is one a plan of this package may start, and that is not the
// same as saying no daemon may start it (G6, F21 still holds, and nothing here
// is approved by being listed): an item whose approval is spent and which the
// ladder has walked to rung 1 is one the ladder's executor resumes under the
// approval that covered it (LadderLaunch). It is listed all the same, because
// what a person decides about the ladder's floor — a new approval over the item
// as it now stands, or a cancellation — is theirs to make, and a queue that
// dropped the items the ladder is carrying would be a list that hides work from
// the one reader who can call it off.
func Queue(s State, view RunView) []WorkItem {
	var out []WorkItem
	for _, w := range planOrder(s, view) {
		if w.Approved == nil && startable(w.Phase) {
			out = append(out, w)
		}
	}
	return out
}

// LadderRuns is how many launches the ladder has spent on one item, counted
// apart from ApprovalAttempts (G15, D2042). The two records the daemon keeps
// describe different runs, so the count is their sum: the ledger carries the
// runs of another recipe the executor launched — rung 0's rebases, the one rung
// 2, the judge, the review of a rebased head (Escalation.OuterAttempts, E7) —
// and the intents carry rung 1's resumes, which are runs of the item's own
// recipe and are the ladder's past the ones a person's approval covers.
//
// A run the executor writes into both records — an outer run recorded as an
// intent under the approval beside the ledger's own count — is counted twice
// here, and that is deliberate: the two records carry no key that joins them,
// and a count that cannot place a run gives the answer that spends less (D4).
// The executor that records them (E10a) writes a ladder run into one of the two
// and not both, which is what makes the sum the count rather than a bound on it.
func LadderRuns(s State, w WorkItem) int {
	n := 0
	if w.Escalation != nil {
		n = w.Escalation.OuterAttempts
	}
	for _, at := range approvalAts(s, w.ID) {
		attempts, covered, ok := approvalAttempts(s, w.ID, at)
		if !ok {
			continue
		}
		normal := 0
		for _, it := range attempts {
			if it.SpecDigest != covered {
				n++
				continue
			}
			normal++
			if normal > ApprovalAttempts {
				n++
			}
		}
	}
	return n
}

// LadderLaunch is the one launch the ladder may make for an item on top of what
// a person's approval plans for it: rung 1's resume, a run of the item's own
// recipe (D2042). Rung 1 is the ladder's floor and today's behaviour — the item
// goes back to its normal recipe loop — and the approval covers it: the one
// standing on the item, or the one a retry spent, whose At the spent marker
// names. What bounds it is the ladder's own count (LadderRuns, G15) and, where
// a person set one, escalation.cost_ceiling (E3).
//
// It is the ladder's executor that asks for this (E10a), for an item a plan
// holds nothing for: wherever the person's own approval still has an attempt to
// give, that attempt is the loop's — started, retried, or declining to be
// retried — and this is what is left once the approval has no attempt left. It
// answers false for an item whose own loop still holds work — an attempt under
// the approval's allowance, or one committed and not reported — because a
// launch beside either of those is the loop's and not the ladder's, and false
// for an item the loop did not fail at: the resume runs the item's own recipe
// again, and a refusal or a cancellation is an answer the second run would
// reach again (failedUnder).
//
// The caps are read here the way Plan reads them, and what comes back approves
// nothing: the approval covers the run, and the ladder has no approval of its
// own (G6, F21). What it starts would be intent-first like any other launch —
// the run id is minted and the intent committed before anything starts (D1231)
// — and that is what does not exist yet: an intent is declared under a person's
// standing approval and nothing else (patch.go's commitIntent), and the item a
// rung 1 resume starts from is one whose approval a retry has already spent, so
// the state would refuse the declaration, and nothing carries this action out
// either (Starter.Start). The write side is E7's file and the rule is reported
// rather than relaxed here, so what the ladder plans for such an item is a
// launch nothing can start (TestLadderResumeIsRefusedByTheWriteSide) — the gap
// that has to close before the executor can walk rung 1 (E10a).
//
// Nothing else on the ladder is this. Every other rung launches a run of
// another recipe — a rebase, the one stronger pass, the judge, a merge, a split
// — and a rung the item is past is a rung whose answer is not another normal
// run of its recipe.
func LadderLaunch(s State, w WorkItem, view RunView, caps Caps, now time.Time) (Action, bool) {
	if caps.KillSwitch || OverCap(s) || BreakerOpen(s, now) {
		// The three questions Plan asks before it launches anything. They are not
		// the ladder's bound — that is LadderRuns and, where a person set one, the
		// cost ceiling (D2042) — they are whether this node launches at all: a
		// start while the budget switch holds spends what a person stopped, one on
		// a node over its size cap acts on a record that may no longer be the whole
		// one, and one while the breaker's question stands is the pause a restart
		// may not lift. now is the server's clock, which is what the pause a
		// workspace's refusal raised is read against (O19): a rung is a run into
		// the same refusal the queue was stopped by, so it waits on the same
		// question and lifts with it.
		return Action{}, false
	}
	if w.Escalation == nil || w.Escalation.Rung != escalation.R1 || (w.Bump != nil && !w.Bump.Bumped) {
		return Action{}, false
	}
	// Waits for `review`, unlike rungs 0 and 2: nothing starts a resume yet, so none can be shown to keep its pinned version.
	if !startable(w.Phase) || !dependenciesDone(s, w) || caps.notMine(w) != "" {
		return Action{}, false
	}
	if _, open := openIntentOf(s, w.ID); open {
		// An attempt is in flight or never started, and the tick's business with
		// it is its own recovery. A launch beside it would be that attempt's run
		// id asked for twice.
		return Action{}, false
	}
	if a := w.Approved; a != nil && normalRunsUnder(s, w, *a) < a.Attempts {
		// The approval still has an attempt to give the item, and rung 1 is where
		// the item goes back to its own recipe loop: what the loop does with that
		// attempt is its own answer (nextAttempt), and the ladder launches nothing
		// beside it. A run the loop will not retry — a refusal, a cancellation —
		// is not one the ladder overrides either: the resume is the run past the
		// two an approval covers, and a person's own attempt is not the ladder's
		// to spend on work a run already declined.
		return Action{}, false
	}
	at, ok := ladderCoveredAt(w)
	if !ok {
		return Action{}, false
	}
	covered, ok := ladderCoveredDigest(s, w, at)
	if !ok || SpecDigest(w) != covered {
		// The approval covers the spec it was given over, and an edit since is
		// another spec: what the ladder resumes is the run the person approved,
		// or nothing at all.
		return Action{}, false
	}
	if !failedUnder(s, w.ID, at, covered) {
		// A resume is the item's own recipe run again, so it is work the loop
		// failed at and nothing else. What the loop answered instead is its
		// answer to the same spec: a refusal is the run's own word on the work
		// — the thing that already stops the retry (nextAttempt) — and a
		// cancellation is a person stopping it. Neither is a run the ladder
		// makes again, whoever paid for the attempt, and a run the ladder
		// started over after a refusal is one it starts over after every
		// further one, up to MaxOuterAttempts.
		return Action{}, false
	}
	if LadderRuns(s, w) >= MaxOuterAttempts {
		return Action{}, false
	}
	if view.Spend[w.ID].AtCeiling() {
		return Action{}, false
	}
	attempt := attemptsCommitted(s, w.ID) + 1
	return Action{
		Kind:       ActionLadder,
		ItemID:     w.ID,
		IntentID:   IntentID(w.ID, attempt),
		Attempt:    attempt,
		Spec:       SpecOf(w),
		Digest:     SpecDigest(w),
		ApprovalAt: at,
	}, true
}

// CommitFunc persists a state a tick has changed. It is the node's write and
// the whole of the atomicity here: a commit that failed wrote nothing, and
// what the starter does after one is nothing.
type CommitFunc func(ctx context.Context, s State) error

// MintFunc mints the run id for one attempt. It is a function because the
// state package knows no run ids (internal/task mints them in the daemon), and
// what it hands back has to be a fresh one: the same id twice is the same run.
type MintFunc func(now time.Time) (string, error)

// ErrItemClaimed is an action this orchestrator may not start: another
// orchestrator holds the claim on the item (D3209). It is not a failure —
// nothing was committed, nothing was started and the state is handed back as it
// was — and the caller that meets it skips the item, spends no cap room on it
// and carries on with the next one (tick's carry).
var ErrItemClaimed = errors.New("orchestrator: another orchestrator holds the item")

// Starter carries out the actions a plan called for, intent first: it claims
// the item, mints the run id, commits the intent that records it, and asks the
// launcher to start it only then. A crash between any two of those leaves a
// state that says which run id belongs to which attempt, so the next tick
// re-issues that same launch instead of minting a second one — which is the
// whole of what makes a daemon that dies mid-cycle spend once (D1231).
type Starter struct {
	Launcher Launcher
	// FollowUp starts a run on an item's pull request (Spec.PR). A starter
	// without it starts none: Launcher is never asked to.
	FollowUp FollowUpLauncher
	Commit   CommitFunc
	Mint     MintFunc
	// Claims is the project's claims (claim.go, D3209), taken before an item's
	// work starts: two orchestrators of one project that both hold the same
	// plan task in front of them are decided by that write, and the one that
	// does not win it starts nothing for the item. Nil is a starter that claims
	// nothing — the resident pass, which makes no write to the node it drives
	// (D1223, D1241) — and then every action is this starter's as it was before
	// there were claims.
	Claims ClaimGuard
	// Upstream reads what an item's context and publications_from build on; a
	// starter without it starts no item that carries either.
	Upstream UpstreamRead
	// ClearSince is Tick.ClearSince.
	ClearSince func(repo string) time.Time
	// unpinned is the stalled step's: a follow-up's task carries no context,
	// so there is nothing for its intent to record.
	unpinned bool
}

// Start carries out one action and returns the state the node now holds. A
// refusal — a commit that did not land, a launcher that would not start, an
// action built on a state somebody else has since changed — is an error, and
// what it leaves behind is exactly what was committed: an intent for a launch
// that did not happen is the record recovery re-issues. A launch and a retry
// record their attempt before anything starts and start the spec the state then
// holds, and a re-issue is checked against the state in hand before it starts,
// so nothing here starts a run the state does not carry — neither a run id the
// state never recorded nor a spec it does not hold.
//
// The item is claimed before it is started (Claims, D3209), so an item another
// orchestrator of the project is already working comes back as ErrItemClaimed:
// the state is handed back as it was, nothing was minted, committed or started,
// and the caller skips the item and goes on with the next action. The claim is
// taken before the intent and not beside the launch, because what the claim
// fences is the work: an orchestrator that committed an intent and found the
// item claimed would leave an attempt the state records and no run may take.
//
// A ladder launch is not one of these (ActionLadder): the write that records an
// attempt is a standing approval's to allow, and the run the ladder asks for is
// one that approval has already spent. Refusing the kind here is what keeps the
// starter from claiming a launch nothing recorded.
func (d Starter) Start(ctx context.Context, s State, a Action, now time.Time) (State, error) {
	if w, ok := s.Item(a.ItemID); ok && a.Kind != ActionAbandon && d.Upstream == nil && len(w.Context)+len(w.PublicationsFrom) > 0 {
		return s, fmt.Errorf("%w: the item %q carries context or publications_from, and this starter cannot read its upstream", ErrInvalid, safetext.OneLine(w.ID))
	}
	switch a.Kind {
	case ActionLaunch, ActionRetry, ActionBump, ActionBeside, ActionMove:
		if err := d.claim(ctx, s, a.ItemID); err != nil {
			return s, err
		}
		return d.begin(ctx, s, a, now)
	case ActionReissue:
		w, err := reissuable(s, a)
		if err != nil {
			return s, err
		}
		spec := attemptSpec(s, w, a.RunID)
		// An intent with no pins would start the run without its inputs.
		if !(Intent{Kind: spec.Kind}).besides() && pinsNothing(spec, w) {
			return s, fmt.Errorf("%w: item %q: the recorded attempt pins nothing for its context or publications_from; cancel it and file it again", ErrContextPin, safetext.OneLine(w.ID))
		}
		if err := d.claim(ctx, s, w.ID); err != nil {
			return s, err
		}
		if spec.TaskDigest == "" && d.Commit != nil && d.preparer(s, spec) != nil {
			stored, err := d.prepare(ctx, s, spec, a.RunID, a.IntentID)
			if err != nil {
				return d.unprepared(ctx, s, spec, a.IntentID, now, err)
			}
			if stored.Digest != "" {
				op := WorkItemOp{ID: w.ID, Intent: &IntentOp{ID: a.IntentID, Base: stored.Base, TaskDigest: stored.Digest}}
				next, err := Apply(s, Patch{BaseRev: s.Rev, Ops: []Op{{Op: OpWorkItemUpsert, WorkItem: &op}}}, Actor{Class: Daemon, Now: now})
				if err != nil {
					return s, err
				}
				if err := d.Commit(ctx, next); err != nil {
					return s, err
				}
				s, spec = next, attemptSpec(next, w, a.RunID)
				spec.JustStored = true
			}
		}
		return d.launch(ctx, s, spec, a.RunID, a.IntentID, now)
	case ActionAbandon:
		return d.abandon(ctx, s, a, now)
	}
	return s, fmt.Errorf("%w: %q is not an action this release carries out", ErrInvalid, safetext.OneLine(string(a.Kind)))
}

// renew gives an open attempt whose stored task is stale a new task under a new
// run ID, in the same intent: it stays one attempt of the approval's. The start
// that follows checks nothing again, so a list that always changes holds nothing.
// An attempt that may have started keeps its task and is held with the reason,
// and one anyone cancelled is refused as any cancelled run is.
func (c *cycle) renew(ctx context.Context, d Starter, s State, a Action, stale error) (State, error) {
	w, _, err := openAttempt(s, a.ItemID, a.IntentID, a.RunID)
	if err != nil {
		return s, err
	}
	if c.tick.Replace == nil {
		return s, stale
	}
	keep := func(err error) error {
		if errors.Is(err, runstore.ErrCancelled) {
			return err
		}
		return &LaunchHeld{By: "its stored task", CycleGoesOn: true, Err: fmt.Errorf("its stale task was not replaced: %w", err)}
	}
	if err := c.mayHaveStarted(ctx, w, a.RunID); err != nil {
		return s, keep(err)
	}
	// Before the new task is stored, so a run that may start leaves no other behind.
	if _, err := c.tick.Replace(ctx, w.Repo, a.RunID); err != nil {
		return s, keep(err)
	}
	runID, err := d.Mint(c.now)
	if err != nil {
		return s, err
	}
	spec := attemptSpec(s, w, a.RunID)
	if w.LastMove != nil {
		// The findings of a move are in its stored task and nowhere else.
		spec.Findings = MoveFindings{Run: a.RunID, Digest: spec.TaskDigest}
	}
	spec.Base, spec.TaskDigest = "", ""
	stored, err := d.prepare(ctx, s, spec, runID, a.IntentID)
	if err != nil {
		return d.unprepared(ctx, s, spec, a.IntentID, c.now, err)
	}
	if stored.Digest == "" {
		return s, stale
	}
	// Asked again on both sides of the write: a person may have cancelled the run.
	if _, err := c.tick.Replace(ctx, w.Repo, a.RunID); err != nil {
		return s, keep(err)
	}
	op := WorkItemOp{ID: w.ID, Intent: &IntentOp{ID: a.IntentID, RunID: &runID, Base: stored.Base, TaskDigest: stored.Digest}}
	next, err := Apply(s, Patch{BaseRev: s.Rev, Ops: []Op{{Op: OpWorkItemUpsert, WorkItem: &op}}}, Actor{Class: Daemon, Now: c.now})
	if err != nil {
		return s, err
	}
	if err := d.Commit(ctx, next); err != nil {
		return s, err
	}
	if _, err := c.tick.Replace(ctx, w.Repo, a.RunID); err != nil {
		if errors.Is(err, runstore.ErrCancelled) && c.tick.Fence != nil {
			// The intent names the new run now, so the cancel moves to it.
			_, ferr := c.tick.Fence(ctx, w.Repo, runID)
			err = errors.Join(err, ferr)
		}
		return next, keep(err)
	}
	w, _ = next.Item(w.ID)
	spec = attemptSpec(next, w, runID)
	spec.JustStored = true
	return d.launch(ctx, next, spec, runID, a.IntentID, c.now)
}

// pinsNothing reports whether spec lacks the pins the item's entries need. A
// bump's context also carries its bumped upstreams, and no other repository.
func pinsNothing(spec Spec, w WorkItem) bool {
	context := len(spec.Context) == len(w.Context)
	if spec.PR != 0 {
		repo := func(entry string) string {
			r, _, _ := strings.Cut(entry, "@")
			return strings.ToLower(r)
		}
		allowed := map[string]bool{}
		for _, e := range w.Context {
			allowed[repo(e)] = true
		}
		for _, in := range spec.PublicationInputs {
			if slices.ContainsFunc(spec.ReleaseBump, func(b ReleaseBump) bool { return b.Name == in.Name }) {
				allowed[repo(in.Repo)] = true
			}
		}
		context = len(spec.Context) >= len(w.Context) &&
			!slices.ContainsFunc(spec.Context, func(e string) bool { return !allowed[repo(e)] })
	}
	return !context || len(spec.PublicationInputs) != len(w.PublicationsFrom)
}

// claim takes this starter's claim on one item of the state, and answers
// ErrItemClaimed when another orchestrator holds it. An item the state does not
// hold is a refusal rather than a claim: a start whose item cannot be read is
// one whose reference cannot be built, and a claim under a guessed reference
// would be a claim on somebody else's item. A twin's run holds the item with or
// without claims: the resident pass takes none.
func (d Starter) claim(ctx context.Context, s State, itemID string) error {
	w, ok := s.Item(itemID)
	if ok {
		if err := heldByTwin(s, w); err != nil {
			return err
		}
	}
	if d.Claims == nil {
		return nil
	}
	if !ok {
		return fmt.Errorf("%w: the state holds no item %q, so no claim of it can be taken", ErrInvalid, safetext.OneLine(itemID))
	}
	return takeClaim(ctx, d.Claims, s.AgentID, w)
}

// twinRunning is another item of w's plan task that has a run going: a queue may
// hold a launch's own item beside the plan's, or two after a move. They share one
// claim, so it cannot tell them apart. shortcut: a ladder run is no attempt in the
// state, so neither this nor a queue's move sees one going, and an older CLI's
// approve asks nothing here; the daemon still starts nothing beside a twin.
func twinRunning(s State, w WorkItem) (WorkItem, bool) {
	for _, o := range s.WorkItems {
		if o.ID == w.ID || !samePlanTask(o.PlanTask, w.PlanTask) {
			continue
		}
		if _, open := openIntentOf(s, o.ID); open || o.Phase == PhaseRunning {
			return o, true
		}
	}
	return WorkItem{}, false
}

// What holds an item whose task another item, or the old queue, has run.
const (
	twinHold = "a run of the same task"
	endHold  = "an approval older than the task's end"
)

// heldByTwin refuses a run of w beside its twin's, and one approved before a twin
// ran the task to an end: no approval lands while a twin runs (Approvable), so
// one no later than the twin's start is older than its end. A twin that only
// failed holds nothing.
func heldByTwin(s State, w WorkItem) error {
	if twin, ok := twinRunning(s, w); ok {
		return &LaunchHeld{By: twinHold, CycleGoesOn: true,
			Err: heldItem(fmt.Sprintf("%s waits: %s is running the same task", safetext.OneLine(w.ID), safetext.OneLine(twin.ID)))}
	}
	at, ok := ladderCoveredAt(w)
	if !ok || w.Phase == PhaseReview {
		return nil
	}
	for _, o := range s.WorkItems {
		if o.ID == w.ID || !samePlanTask(o.PlanTask, w.PlanTask) {
			continue
		}
		ended := o.Phase == PhaseReview || o.Phase.Done()
		if slices.ContainsFunc(s.Intents, func(it Intent) bool {
			return IntentItem(it.ID) == o.ID && it.ownRun() && !at.After(it.At) && (ended || it.Outcome == OutcomeSucceeded)
		}) {
			return endedSince(w.ID)
		}
	}
	return nil
}

// heldItem is why an item waits for another run of its own task. It is an
// ErrItemClaimed that does not say so: no other orchestrator is involved.
type heldItem string

func (e heldItem) Error() string { return string(e) }

func (e heldItem) Is(target error) bool { return target == ErrItemClaimed }

// errTaskEnded is TakeApproved's refusal, which knows the task and not the item.
var errTaskEnded = errors.New("orchestrator: the task ended after the approval")

// endedSince holds an item whose plan task ended after its approval.
func endedSince(itemID string) error {
	return &LaunchHeld{By: endHold, CycleGoesOn: true,
		Err: heldItem(safetext.OneLine(itemID) + " is held: its task finished or its pull request merged after this approval; approve it again to run it once more")}
}

func takeClaim(ctx context.Context, claims ClaimGuard, agentID string, w WorkItem) error {
	ref := ClaimRef(agentID, w)
	take := claims.Take
	// An item in review goes on with its own pull request, not with a new run.
	if at, ok := ladderCoveredAt(w); ok && w.Phase != PhaseReview {
		take = func(ctx context.Context, ref ItemRef) (bool, error) { return claims.TakeApproved(ctx, ref, at) }
	}
	taken, err := take(ctx, ref)
	if errors.Is(err, errTaskEnded) {
		return endedSince(w.ID)
	}
	if err != nil {
		return err
	}
	if !taken {
		return fmt.Errorf("%w: the claim on the item %q is held by another orchestrator", ErrItemClaimed, safetext.OneLine(w.ID))
	}
	return nil
}

// begin is the intent-first start of a new attempt: mint the run id, commit
// the intent that records it, and start it only once the write has landed. What
// it starts is the spec of the item that write left, not the one the action
// named: the state is the record of what a person approved, and an action is a
// proposal built from an earlier read of it.
func (d Starter) begin(ctx context.Context, s State, a Action, now time.Time) (State, error) {
	if d.Mint == nil || d.Commit == nil || d.Launcher == nil {
		return s, errors.New("orchestrator: the starter carries no launcher, no commit or no mint, and a start it cannot record is one it must not make")
	}
	bump, move := a.Kind == ActionBump, a.Kind == ActionMove
	beside := a.Kind == ActionBeside || move && a.Spec.Kind == IntentRebase
	var pins []string
	var inputs []PublicationInput
	var pr int
	var releases []ReleaseBump
	if bump {
		// The action carries a bump's pins; a refusal here commits nothing.
		if w, ok := s.Item(a.ItemID); !ok || a.Spec.PR <= 0 || len(a.Spec.ReleaseBump) == 0 || pinsNothing(a.Spec, w) || d.FollowUp == nil {
			return s, fmt.Errorf("%w: item %q: a bump needs a pull request, a release_bump, its pins and a follow-up launcher", ErrInvalid, safetext.OneLine(a.ItemID))
		}
		pins, inputs, pr, releases = a.Spec.Context, a.Spec.PublicationInputs, a.Spec.PR, a.Spec.ReleaseBump
	} else if beside && !move {
		if !(Intent{Kind: a.Spec.Kind}).besides() || a.Spec.Kind == IntentLand || d.preparer(s, a.Spec) == nil {
			return s, fmt.Errorf("%w: item %q: this starter starts no %q run", ErrInvalid, safetext.OneLine(a.ItemID), safetext.OneLine(string(a.Spec.Kind)))
		}
		pins, inputs, pr = a.Spec.Context, a.Spec.PublicationInputs, a.Spec.PR
	} else if w, ok := s.Item(a.ItemID); ok && !d.unpinned {
		if move && (a.Move == nil || d.preparer(s, a.Spec) == nil) {
			return s, fmt.Errorf("%w: item %q: this starter starts no move", ErrInvalid, safetext.OneLine(w.ID))
		}
		if pr = a.Spec.PR; pr != 0 && d.FollowUp == nil {
			return s, fmt.Errorf("%w: item %q: this starter has no follow-up launcher", ErrInvalid, safetext.OneLine(w.ID))
		}
		var err error
		if pins, inputs, err = d.pins(ctx, s, w); err != nil {
			return s, fmt.Errorf("%w: item %q: %w", ErrContextPin, safetext.OneLine(w.ID), err)
		}
	}
	if c, ok := d.Launcher.(LaunchChecker); ok {
		if err := c.CheckLaunch(ctx, a.Spec); err != nil {
			return s, err
		}
	}
	runID, err := d.Mint(now)
	if err != nil {
		return s, err
	}
	op := WorkItemOp{
		ID:     a.ItemID,
		Intent: &IntentOp{ID: a.IntentID, RunID: &runID, SpecDigest: &a.Digest, ApprovalAt: &a.ApprovalAt, Context: pins, PublicationInputs: inputs, PR: pr, ReleaseBump: releases},
	}
	if !bump && !beside {
		op.RunID = &runID
	}
	if move {
		op.LastMove = &LastMove{Move: a.Move.Move, At: now, HeadSHA: a.Move.HeadSHA}
	}
	if w, ok := s.Item(a.ItemID); ok && move && beside && w.Phase != PhaseReview {
		review := PhaseReview
		op.Phase = &review
	}
	if w, ok := s.Item(a.ItemID); ok && !bump && !beside && w.Phase != PhaseQueued {
		// failed and blocked reach queued on their way to an attempt, and the
		// phase table has no direct edge from either: the same write that
		// declares the attempt moves the item first.
		queued := PhaseQueued
		op.Phase = &queued
		if w.Phase == PhaseBlocked && strings.HasPrefix(w.Note, blockNoteMark) {
			// The daemon's note says why it was blocked, which this start ends.
			none := ""
			op.Note = &none
		}
	}
	if a.Note != "" {
		op.Note = &a.Note
	}
	declare := func() (State, error) {
		return Apply(s, Patch{BaseRev: s.Rev, Ops: []Op{{Op: OpWorkItemUpsert, WorkItem: &op}}}, Actor{Class: Daemon, Now: now})
	}
	// The task is stored before the intent is committed, so the intent names it.
	// One that could not be stored is recorded without it, as before schema 10:
	// its refusal is settled the same way, and a re-issue stores the task first.
	var unstored error
	if d.preparer(s, a.Spec) != nil {
		op.Intent.Kind, op.Intent.Engine = a.Spec.Kind, a.Spec.Engine
		if op.Intent.Kind == "" {
			op.Intent.Kind = IntentRun
			if pr != 0 {
				op.Intent.Kind = IntentFollowUp
			}
		}
		// Declared on paper first, under a digest that stands in for the task's: an
		// intent the patch layer refuses must leave no task behind.
		op.Intent.Base, op.Intent.TaskDigest = "main", a.Digest
		paper, err := declare()
		if err != nil {
			return s, err
		}
		op.Intent.Base, op.Intent.TaskDigest = "", ""
		w, _ := paper.Item(a.ItemID)
		spec := attemptSpec(paper, w, runID)
		spec.Base, spec.TaskDigest = "", ""
		spec.Findings, spec.Reviews, spec.MoveBrief = a.Spec.Findings, a.Spec.Reviews, a.Spec.MoveBrief
		var stored StoredTask
		stored, unstored = d.prepare(ctx, paper, spec, runID, a.IntentID)
		if (beside || move) && unstored == nil && stored.Digest == "" {
			unstored = fmt.Errorf("%w: item %q: no task was stored for run %s", ErrInvalid, safetext.OneLine(a.ItemID), runID)
		}
		var deferred *DeferredRefusal
		if move && errors.As(unstored, &deferred) {
			return s, &itemWritten{cmp.Or(deferred.Settle(ctx), deferred.Err)}
		}
		if (beside || move) && unstored != nil {
			return s, unstored
		}
		op.Intent.Base, op.Intent.TaskDigest = stored.Base, stored.Digest
	}
	next, err := declare()
	if err != nil {
		return s, err
	}
	if err := d.Commit(ctx, next); err != nil {
		if unstored != nil {
			// A launcher that wrote the item itself moved the node: say why.
			err = fmt.Errorf("%w (its task was not stored: %v)", err, unstored)
		}
		return s, err
	}
	w, ok := next.Item(a.ItemID)
	if !ok {
		return next, fmt.Errorf("%w: the attempt of %q was committed for no item the state carries, and a start whose spec cannot be read is one it must not make", ErrInvalid, safetext.OneLine(a.ItemID))
	}
	if unstored != nil {
		return d.unprepared(ctx, next, attemptSpec(next, w, runID), a.IntentID, now, unstored)
	}
	spec := attemptSpec(next, w, runID)
	spec.JustStored = spec.TaskDigest != ""
	return d.launch(ctx, next, spec, runID, a.IntentID, now)
}

// unprepared settles a committed attempt whose task could not be stored.
func (d Starter) unprepared(ctx context.Context, s State, spec Spec, intentID string, now time.Time, err error) (State, error) {
	var deferred *DeferredRefusal
	if errors.As(err, &deferred) {
		err = deferred.Settle(ctx)
	}
	return d.settle(ctx, s, spec, intentID, now, err)
}

// preparer is the launcher of spec's run where its task is stored before its
// intent, and nil where it is not: the launcher cannot, or the node is not at
// schema 10 yet and has no room for what the intent would say.
func (d Starter) preparer(s State, spec Spec) any {
	if s.SchemaVersion < 10 {
		return nil
	}
	if spec.followsUp() {
		if p, ok := d.FollowUp.(FollowUpPreparer); ok {
			return p
		}
		return nil
	}
	if p, ok := d.Launcher.(TaskPreparer); ok {
		return p
	}
	return nil
}

// prepare stores the task of one attempt the state s declares.
func (d Starter) prepare(ctx context.Context, s State, spec Spec, runID, intentID string) (StoredTask, error) {
	switch p := d.preparer(s, spec).(type) {
	case FollowUpPreparer:
		return p.PrepareFollowUp(ctx, followUpOf(s, spec, runID, intentID))
	case TaskPreparer:
		return p.PrepareTask(ctx, spec, runID)
	}
	return StoredTask{}, fmt.Errorf("%w: this starter stores no task", ErrInvalid)
}

// followsUp reports whether the run continues its pull request. A review or a
// judge only reads the one it names.
func (s Spec) followsUp() bool { return s.PR != 0 && !(Intent{Kind: s.Kind}).Judges() }

func followUpOf(s State, spec Spec, runID, intentID string) FollowUpRequest {
	w, _ := s.Item(spec.ItemID)
	own := runIDsOf(s, w)
	if w.Escalation != nil {
		own = append(own, w.Escalation.RunID)
	}
	first := retried(s, spec.ItemID, intentID)
	return FollowUpRequest{Item: w, RunID: runID, Spec: spec, Retry: first != "", First: first, Own: own}
}

// ItemRefused is a launch refused for what the item itself says, such as a
// title or a stored task that is not valid. Every retry would be refused again,
// so the item is blocked and the other items carry on. A launcher marks only
// that: an outage or a full project must never block an approved item.
type ItemRefused struct{ Err error }

func (e *ItemRefused) Error() string { return e.Err.Error() }

func (e *ItemRefused) Unwrap() error { return e.Err }

// launch starts a committed attempt: a follow-up through FollowUp and never
// Launcher. A follow-up refused is abandoned, which blocks the item with the
// reason, so a permanent refusal is not re-issued for ever.
func (d Starter) launch(ctx context.Context, s State, spec Spec, runID, intentID string, now time.Time) (State, error) {
	if !spec.followsUp() {
		return d.settle(ctx, s, spec, intentID, now, d.start(ctx, spec, runID))
	}
	if d.FollowUp == nil {
		return s, fmt.Errorf("%w: item %q: this starter has no follow-up launcher", ErrInvalid, safetext.OneLine(spec.ItemID))
	}
	return d.settle(ctx, s, spec, intentID, now, d.FollowUp.LaunchFollowUp(ctx, followUpOf(s, spec, runID, intentID)))
}

// settle is what a committed attempt's launch came to.
func (d Starter) settle(ctx context.Context, s State, spec Spec, intentID string, now time.Time, err error) (State, error) {
	if errors.Is(err, ErrFollowUpRefused) {
		return d.abandon(ctx, s, Action{ItemID: spec.ItemID, IntentID: intentID, Reason: safetext.OneLine(strings.TrimPrefix(err.Error(), ErrFollowUpRefused.Error()+": "))}, now)
	}
	if errors.Is(err, ErrFollowUpBusy) {
		if it, ok := openIntentOf(s, spec.ItemID); ok && now.Sub(waitedSince(d.ClearSince, it.At, spec.Repo)) >= followUpBusyLimit {
			return d.abandon(ctx, s, Action{ItemID: spec.ItemID, IntentID: intentID, Reason: "the follow-up could not start for 24h: " + safetext.OneLine(strings.TrimPrefix(err.Error(), ErrFollowUpBusy.Error()+": "))}, now)
		}
	}
	return d.refused(ctx, s, spec, intentID, now, err)
}

// retried is the run of the first attempt under an intent's approval, or "" when
// the intent is that attempt. A release bump retries nothing: it starts on a
// pull request whatever moved it.
func retried(s State, itemID, intentID string) string {
	for _, it := range s.Intents {
		if it.ID == intentID {
			attempts, _, _ := approvalAttempts(s, itemID, it.ApprovalAt)
			if slices.IndexFunc(attempts, func(a Intent) bool { return a.ID == intentID }) > 0 {
				return attempts[0].RunID
			}
		}
	}
	return ""
}

// refused blocks the item of a launch refused as ItemRefused and hands back
// every other answer. A starter with no commit (the resident pass) cannot
// block anything, so it reports the refusal.
func (d Starter) refused(ctx context.Context, s State, spec Spec, intentID string, now time.Time, err error) (State, error) {
	var item *ItemRefused
	if d.Commit == nil || !errors.As(err, &item) {
		return s, err
	}
	return d.abandon(ctx, s, Action{ItemID: spec.ItemID, IntentID: intentID, Reason: safetext.OneLine(err.Error())}, now)
}

// pins is w's context as a run reads it: a bare entry as it is, `@<ref>` as
// the commit it names now, and `@item:` as its upstream's ready head, or bare
// once that upstream is merged (D4876). Its publications_from are the versions
// the same upstream records hold (D4878).
func (d Starter) pins(ctx context.Context, s State, w WorkItem) ([]string, []PublicationInput, error) {
	// One read per upstream, so its head and its versions are of one run.
	records := map[string]*runstore.Record{}
	upstream := func(up WorkItem) (*runstore.Record, error) {
		if rec, ok := records[up.ID]; ok {
			return rec, nil
		}
		rec, err := d.Upstream(ctx, up.Repo, runIDsOf(s, up))
		if err != nil {
			return nil, err
		}
		rec = usableIn(up.Phase, rec)
		records[up.ID] = rec
		return rec, nil
	}
	var out []string
	for _, entry := range w.Context {
		repo, ref, id, err := ContextEntry(entry)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case id != "":
			up, ok := s.Item(id)
			if !ok {
				return nil, nil, fmt.Errorf("its upstream %s is not an item", id)
			}
			if up.Phase == PhaseDone {
				break
			}
			if up.Phase != PhaseReview {
				return nil, nil, fmt.Errorf("its upstream %s is %s", id, up.Phase)
			}
			rec, err := upstream(up)
			if err != nil {
				return nil, nil, err
			}
			if rec == nil || rec.PushedHead == "" {
				return nil, nil, fmt.Errorf("its upstream %s has no ready run that pushed a commit", id)
			}
			ref = rec.PushedHead
		case ref != "" && task.ContextEntryProblem(repo+"@"+ref) != "":
			p, ok := d.Launcher.(RefPinner)
			if !ok {
				return nil, nil, fmt.Errorf("this starter cannot pin %s@%s", repo, ref)
			}
			if ref, err = p.PinRef(ctx, w.Repo, repo, ref); err != nil {
				return nil, nil, err
			}
		}
		if ref != "" {
			if problem := task.ContextEntryProblem(repo + "@" + ref); problem != "" {
				return nil, nil, fmt.Errorf("the commit %q for %s %s", safetext.OneLine(ref), repo, problem)
			}
			repo += "@" + ref
		}
		out = append(out, repo)
	}
	var inputs []PublicationInput
	for _, entry := range w.PublicationsFrom {
		id, name, _ := strings.Cut(entry, ":")
		up, ok := s.Item(id)
		if !ok {
			return nil, nil, fmt.Errorf("its upstream %s is not an item", id)
		}
		if up.Phase != PhaseRunning && up.Phase != PhaseReview && up.Phase != PhaseDone {
			return nil, nil, fmt.Errorf("its upstream %s is %s", id, up.Phase)
		}
		if slices.ContainsFunc(inputs, func(in PublicationInput) bool { return in.Name == name }) {
			return nil, nil, fmt.Errorf("publications_from takes %s twice", name)
		}
		rec, err := upstream(up)
		if err != nil {
			return nil, nil, err
		}
		if rec == nil {
			return nil, nil, fmt.Errorf("its upstream %s has no run to take %s from", id, name)
		}
		p, found, err := rec.FindPublication(name)
		if err != nil {
			return nil, nil, err
		}
		if !found || (p.Status != runstore.PublicationPublished && p.Status != runstore.PublicationReused) || !task.ValidPublicationVersion(p.Version) {
			return nil, nil, fmt.Errorf("its upstream %s has no published %s", id, name)
		}
		repo, err := task.CanonicalRepo(up.Repo)
		if err != nil {
			return nil, nil, fmt.Errorf("its upstream %s: %w", id, err)
		}
		in := PublicationInput{Name: name, Version: p.Version, Run: rec.RunID, Repo: repo}
		// The record's own `pr`, which is what the run report reads.
		if rec.PR != nil {
			in.PR = rec.PR.Number
		}
		inputs = append(inputs, in)
	}
	return out, inputs, nil
}

// start asks the launcher for one run id and refuses an answer that is not the
// id the state recorded.
func (d Starter) start(ctx context.Context, spec Spec, runID string) error {
	if d.Launcher == nil {
		return errors.New("orchestrator: the starter carries no launcher, and a start it cannot make is one it must not claim")
	}
	got, err := d.Launcher.Launch(ctx, spec, runID)
	if err != nil {
		return err
	}
	if got != runID {
		return fmt.Errorf("%w: the launcher started %q for the launch recorded as %q, and a second run id is a run the state does not carry", ErrInvalid, safetext.OneLine(got), safetext.OneLine(runID))
	}
	return nil
}

// close abandons an attempt nothing may start. The intent records that nothing
// ran under its run id, and an item a run is moving through is left blocked
// with the reason on it, where a person can see it: an item left running with
// no run behind it is one no tick could ever pick up again. An item already
// failed or blocked is left where it stands — both are states a person reads,
// and the phase table has no edge from either to blocked, so writing one there
// would be a refusal for every attempt of a failed item rather than a move.
func (d Starter) abandon(ctx context.Context, s State, a Action, now time.Time) (State, error) {
	if d.Commit == nil {
		return s, errors.New("orchestrator: the starter carries no commit, and a change it cannot record is one it must not make")
	}
	outcome := OutcomeAbandoned
	op := WorkItemOp{ID: a.ItemID, Intent: &IntentOp{ID: a.IntentID, Outcome: &outcome}}
	w, ok := s.Item(a.ItemID)
	// What goes beside the item's work ends alone: a stopped item also keeps the
	// note that says why it stopped.
	beside := slices.ContainsFunc(s.Intents, func(it Intent) bool { return it.ID == a.IntentID && it.besides() })
	if it, open := openIntentOf(s, a.ItemID); open && it.ID == a.IntentID {
		op.Phase = rebaseBack(s, w, it, outcome)
	}
	if ok && !beside && !w.Phase.Done() && w.Phase != PhaseBlocked && w.Phase != PhaseFailed && a.Reason != abandonBumpReapproved {
		blocked := PhaseBlocked
		op.Phase = &blocked
	}
	if it, ok := openBump(s, a.ItemID); ok && it.ID == a.IntentID {
		// The mark a re-approval reads (reopenBump): it outlives the intent.
		if w, ok := s.Item(a.ItemID); ok {
			b := BumpState{}
			if w.Bump != nil {
				b = *w.Bump
			}
			op.Bump = &b
		}
	}
	if a.Reason != "" && !(beside && w.Phase != PhaseReview) {
		note := a.Reason
		if it, open := openIntentOf(s, a.ItemID); open && it.ID == a.IntentID && it.Kind == IntentReview {
			note = reviewNote(it, note)
		}
		op.Note = &note
	}
	next, err := Apply(s, Patch{BaseRev: s.Rev, Ops: []Op{{Op: OpWorkItemUpsert, WorkItem: &op}}}, Actor{Class: Daemon, Now: now})
	if err != nil {
		return s, err
	}
	if err := d.Commit(ctx, next); err != nil {
		return s, err
	}
	return next, nil
}
