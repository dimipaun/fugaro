package orchestrator

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// The refusals a patch meets. They are values so a caller can tell the cases
// apart: a stale revision is a re-read and a retry, a refusal by class is not,
// and a caller that treats the two the same either loops or gives up early.
var (
	ErrStaleRev        = errors.New("orchestrator: the patch was built from another revision")
	ErrUnknownOp       = errors.New("orchestrator: unknown op")
	ErrOpPayload       = errors.New("orchestrator: the op does not carry the payload its kind takes")
	ErrActorNotAllowed = errors.New("orchestrator: this class of actor may not do that")
	ErrNotFound        = errors.New("orchestrator: no such work item, decision or fact")
	ErrDigestMismatch  = errors.New("orchestrator: the digest is not the item's current spec digest")
	ErrSchemaVersion   = errors.New("orchestrator: the state carries a schema version this release does not write")
	ErrTooLarge        = errors.New("orchestrator: the state is over its size target")
	ErrInvalid         = errors.New("orchestrator: the state or the patch is not shaped as this release reads it")
	ErrIntentDeclared  = errors.New("orchestrator: the intent is already declared")
)

// MaxOps bounds one patch. A patch is a caller's list of changes, so its
// length is the caller's to choose, and this is where it stops being: the
// schema publishes the same number, and a patch of a hundred thousand ops is
// not a change anybody read.
const MaxOps = 64

// Patch is one typed change to a state. It carries the revision it was built
// from, so a patch built against a state somebody else has since changed is
// refused rather than landing on top of it, and the ops in order.
type Patch struct {
	BaseRev int64 `json:"base_rev"`
	Ops     []Op  `json:"ops"`
}

// OpKind is an op's name. The vocabulary is closed and small on purpose: an
// agent never writes state, it can only ask for one of these, and code
// decides whether it may (G1).
type OpKind string

const (
	OpWorkItemUpsert  OpKind = "work_item_upsert"
	OpWorkItemApprove OpKind = "work_item_approve"
	OpPlanApprove     OpKind = "plan_approve"
	OpWorkItemInherit OpKind = "work_item_inherit"
	OpWorkItemCancel  OpKind = "work_item_cancel"
	OpWorkItemArchive OpKind = "work_item_archive"
	OpWorkItemLand    OpKind = "work_item_land"
	OpDecisionAdd     OpKind = "decision_add"
	OpDecisionResolve OpKind = "decision_resolve"
	OpFactSet         OpKind = "fact_set"
	OpFactDelete      OpKind = "fact_delete"
	OpGoalSet         OpKind = "goal_set"
	OpCompact         OpKind = "compact"
)

// OpKinds is the whole vocabulary.
var OpKinds = []OpKind{
	OpWorkItemUpsert, OpWorkItemApprove, OpPlanApprove, OpWorkItemInherit, OpWorkItemCancel, OpWorkItemArchive, OpWorkItemLand,
	OpDecisionAdd, OpDecisionResolve, OpFactSet, OpFactDelete, OpGoalSet, OpCompact,
}

// Known reports whether k is one of the ops.
func (k OpKind) Known() bool {
	for _, o := range OpKinds {
		if o == k {
			return true
		}
	}
	return false
}

// Op is one op: its kind and the payload that kind takes. Every field is a
// pointer so that "absent" and "set to the zero value" are different things:
// an upsert changes what it carries and leaves the rest alone, which is how
// the daemon moves a phase without rewriting — and re-digesting — a brief.
type Op struct {
	Op          OpKind         `json:"op"`
	WorkItem    *WorkItemOp    `json:"work_item,omitempty"`
	Approve     *ApproveOp     `json:"approve,omitempty"`
	PlanApprove *PlanApproveOp `json:"plan_approve,omitempty"`
	Inherit     *InheritOp     `json:"inherit,omitempty"`
	Cancel      *CancelOp      `json:"cancel,omitempty"`
	Archive     *ArchiveOp     `json:"archive,omitempty"`
	Land        *LandOp        `json:"land,omitempty"`
	Decision    *DecisionOp    `json:"decision,omitempty"`
	Resolve     *ResolveOp     `json:"resolve,omitempty"`
	Fact        *FactOp        `json:"fact,omitempty"`
	Goal        *GoalOp        `json:"goal,omitempty"`
}

// WorkItemOp is what a work_item_upsert carries: the declaration a person or
// a session writes, and the bookkeeping only the daemon may write. There is
// no approval field: an approval comes from work_item_approve and from
// nothing else, because the digest it binds is computable by anyone who can
// read the item.
type WorkItemOp struct {
	ID        string  `json:"id"`
	Title     *string `json:"title,omitempty"`
	Repo      *string `json:"repo,omitempty"`
	Recipe    *string `json:"recipe,omitempty"`
	RigorTier *string `json:"rigor_tier,omitempty"`
	Spec      *string `json:"spec,omitempty"`
	Brief     *string `json:"brief,omitempty"`
	// BriefSHA256 travels with Brief, its summary. A Brief alone clears it.
	BriefSHA256 *string   `json:"brief_sha256,omitempty"`
	DependsOn   *[]string `json:"depends_on,omitempty"`
	Context     *[]string `json:"context,omitempty"`
	Publish     *[]string `json:"publish,omitempty"`
	// PublicationsFrom entries are `<item>:<name>`.
	PublicationsFrom *[]string `json:"publications_from,omitempty"`
	Note             *string   `json:"note,omitempty"`
	// BodySHA256 and PlanTask are declarations like the fields above them: the
	// ingest writes the first and a plan import the second. They are digested,
	// so writing one is an edit and an edit revokes a standing approval.
	BodySHA256 *string `json:"body_sha256,omitempty"`
	PlanTask   *string `json:"plan_task,omitempty"`
	// Hold is the pause a person or a session puts on one item, carried here
	// rather than as a field of WorkItem because the state document is closed:
	// a field added to it is a node the release behind refuses, while this is
	// stored as the item's hold fact (HoldFactKey), which no reader has to know
	// to carry. While it stands the daemon's launch selection skips the item,
	// and clearing it lets the work go on. It is not digested — it is a fact,
	// not a declaration — so holding an approved item does not revoke the
	// approval and releasing it needs no new one. It is the person's or their
	// session's rather than the daemon's: pausing and resuming one item is what
	// a session acting for a person does, and it moves no phase.
	Hold *bool `json:"hold,omitempty"`

	Phase           *Phase      `json:"phase,omitempty"`
	RunID           *string     `json:"run_id,omitempty"`
	SpentApprovalAt *time.Time  `json:"spent_approval_at,omitempty"`
	Attempts        *int        `json:"attempts,omitempty"`
	Intent          *IntentOp   `json:"intent,omitempty"`
	Escalation      *Escalation `json:"escalation,omitempty"`
	// External is the ticket the item came from and Adopted is the mark of a
	// run the daemon took over: both are the daemon's alone to write, the
	// first because it is the dedupe key the ingest holds unique (D2728) and
	// the second because only the daemon knows which runs it adopted (D2702).
	External *string `json:"external,omitempty"`
	Adopted  *bool   `json:"adopted,omitempty"`
	// ClearApproval takes the standing approval off an item, for the daemon
	// and for a person taking their own word back. It is how a stop leaves an
	// item no plan will start (stalledStop): an approval a stop left standing
	// is one nextAttempt would launch the follow-up from. It never writes an
	// approval — an approval comes from work_item_approve and nowhere else —
	// and an item that carries none is unchanged by it.
	ClearApproval *bool      `json:"clear_approval,omitempty"`
	Bump          *BumpState `json:"bump,omitempty"`
	// Footprint is the plan import's. It moves no digest, so the decision agent
	// may not write it: it would widen what an approval covers.
	Footprint *[]string `json:"footprint,omitempty"`
	// Landing is the landing step's. One with no step clears it.
	Landing *Landing `json:"landing,omitempty"`
	// LastMove is the next-move step's.
	LastMove *LastMove `json:"last_move,omitempty"`
}

// IntentOp declares the attempt a launch is for, or records how one ended.
// The declaration carries the run id minted before the start, the digest of
// the spec being launched and the At of the approval it spends; a later
// upsert carrying only Outcome records what the run reported.
type IntentOp struct {
	ID         string     `json:"id"`
	RunID      *string    `json:"run_id,omitempty"`
	SpecDigest *Digest    `json:"spec_digest,omitempty"`
	ApprovalAt *time.Time `json:"approval_at,omitempty"`
	Outcome    *Outcome   `json:"outcome,omitempty"`
	// Context and PublicationInputs travel with the declaration alone.
	Context           []string           `json:"context,omitempty"`
	PublicationInputs []PublicationInput `json:"publication_inputs,omitempty"`
	// PR is the pull request the attempt continues, a retry's or a bump's, and
	// ReleaseBump is a bump's alone. Both travel with the declaration too.
	PR          int           `json:"pr,omitempty"`
	ReleaseBump []ReleaseBump `json:"release_bump,omitempty"`
	// Kind and Engine travel with the declaration alone (schema 10). So do Base
	// and TaskDigest, which an open intent that names no task may also take once,
	// before its run starts. With a run ID they replace the task of an open intent
	// whose run never started.
	Kind       IntentKind `json:"kind,omitempty"`
	Engine     string     `json:"engine,omitempty"`
	Base       string     `json:"base,omitempty"`
	TaskDigest Digest     `json:"task_digest,omitempty"`
}

// declares reports whether the op carries anything of a declaration, beside the
// base and the digest of its task.
func (op IntentOp) declares() bool {
	return op.RunID != nil || op.SpecDigest != nil || op.ApprovalAt != nil || op.Context != nil || op.PublicationInputs != nil ||
		op.PR != 0 || op.ReleaseBump != nil || op.Kind != "" || op.Engine != ""
}

// renewedBy reports whether op gives the open intent another stored task under
// another run ID, and nothing else.
func (it Intent) renewedBy(op IntentOp) bool {
	if it.Outcome != "" || it.TaskDigest == "" || op.Outcome != nil || op.RunID == nil || *op.RunID == it.RunID || op.Base == "" || op.TaskDigest == "" {
		return false
	}
	op.RunID = nil
	return !op.declares()
}

// ApproveOp is a person's go for one work item. It carries the digest the
// person was shown, and Apply refuses it unless that is still the item's
// digest: the approval covers the spec that was read, not whatever the item
// has become.
type ApproveOp struct {
	ID         string `json:"id"`
	SpecDigest Digest `json:"spec_digest"`
}

// ArchiveOp moves a work item out of the work list and into the archived
// list, with the outcome it ended with.
type ArchiveOp struct {
	ID      string `json:"id"`
	Outcome string `json:"outcome"`
}

// CancelOp stops one work item that nothing is running: the item moves to
// cancelled with the reason it was stopped for, and a later archive takes it
// out of the work list like any other finished item.
type CancelOp struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// DecisionOp raises a question and names the class that has to answer it.
type DecisionOp struct {
	ID        string `json:"id"`
	Question  string `json:"question"`
	WaitingOn On     `json:"waiting_on"`
}

// ResolveOp answers a question. Who answered is the actor, not a field: the
// class in the patch is checked against the class the decision waits on.
type ResolveOp struct {
	ID     string `json:"id"`
	Answer string `json:"answer"`
}

// FactOp sets or deletes one fact. A set needs a value, a delete must not
// carry one, so a patch that means one and carries the other is refused
// instead of guessed at.
type FactOp struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// GoalOp is the orchestrator's goal: it is the standing instruction every loop
// of the daemon is measured against, and a person's own word is what sets it,
// whether they type the patch or a session carries it for them.
type GoalOp struct {
	Goal string `json:"goal"`
}

// Actor is who sent a patch: the class that decides what the patch may do,
// a name for the record, and the server time the caller read before building
// the patch. Stamps come from here and never from an op's own fields, so a
// caller cannot backdate an approval or an intent.
type Actor struct {
	Class Class
	Name  string
	Now   time.Time
	// EndedRuns is the runs the caller read as over or never started, which is
	// what lets a cancel stop an item the document still calls running.
	EndedRuns []string
	// LostRuns is the ended ones nothing will ever report on, so the cancel
	// closes their attempt itself.
	LostRuns []string
	// RunsPerTask is the project's published limit, which a new approval stores.
	// Unset, and one that could not be read, is the default.
	RunsPerTask projectpolicy.RunsPerTask
	// Unreferenced is the review items the caller read every orchestrator to
	// find no dependency on; a compaction drops no other review item.
	Unreferenced []string
}

// Apply returns the state a patch makes of another one, or the refusal that
// stops it. It is a pure function — the same state, patch and actor always
// give the same answer — and it is the whole fence: the class of the actor
// decides which ops may land, what an op carries decides what it changes, and
// the result is validated before it is handed back, so a caller cannot write
// a state this release would not read.
func Apply(s State, p Patch, a Actor) (State, error) {
	if !a.Class.Known() {
		return State{}, fmt.Errorf("%w: %q is not a class of actor", ErrActorNotAllowed, safetext.OneLine(string(a.Class)))
	}
	if a.Now.IsZero() {
		return State{}, fmt.Errorf("%w: the actor carries no server time, and every stamp in the document comes from one", ErrActorNotAllowed)
	}
	// The state it starts from gets every check but the size target: a node
	// over that target is exactly the corner the compaction op exists to leave,
	// and a fence that refused to read it would refuse the write that fixes it.
	// The state it makes is held to the size below, on this function's own
	// terms rather than the validator's.
	if err := validateState(s, false); err != nil {
		return State{}, err
	}
	if p.BaseRev != s.Rev {
		return State{}, fmt.Errorf("%w: the patch is built from revision %d and the state is at %d", ErrStaleRev, p.BaseRev, s.Rev)
	}
	if err := ValidatePatch(p); err != nil {
		return State{}, err
	}
	compact := isCompactPatch(p)
	next := s.Clone()
	for i, op := range p.Ops {
		if err := applyOp(&next, op, a); err != nil {
			return State{}, fmt.Errorf("op %d: %w", i+1, err)
		}
	}
	next.Rev = s.Rev + 1
	next.Counters = DecisionCalls(next, a.Now)
	if err := validateState(next, false); err != nil {
		return State{}, err
	}
	// The size target is every write's, with two repairs admitted over it.
	//
	// The first is a patch whose result is not larger than the state it came
	// from: a node over its cap refuses the fold that would move its work
	// forward, and a fold that shrinks the node — the outcome written, the item
	// moved terminal, the approval cleared — is the way out of a corner the
	// compaction alone cannot leave when the node's own work in flight is what
	// fills it. So the fence is growth, and a patch that holds or shrinks the
	// node lands.
	//
	// The second is the fold's own write (foldWrite), which cannot help but
	// grow the node a little: the outcome it records is a field the document
	// does not carry yet. It is admitted because it is the write that ends the
	// attempts, and an ended attempt is the only thing that makes an item
	// terminal for the retention to take — a fence that refused it would leave
	// a node at its cap full of `running` items that no pass can shrink
	// (compact.go, and requirement (d)). A compaction is held to the stricter
	// rule it always was — it must strictly shrink, because a compaction that
	// drops nothing is not a write at all (compact.go's compacted).
	over := OverCap(next)
	shrunk := stateBytes(next) < stateBytes(s)
	if over && ((stateBytes(next) > stateBytes(s) && !foldWrite(a.Class, s, p.Ops)) || (compact && !shrunk)) {
		return State{}, fmt.Errorf("%w: %d bytes, the target is %d", ErrTooLarge, stateBytes(next), MaxStateBytes)
	}
	return next, nil
}

// foldWrite reports whether ops are the fold's own write: at least one outcome
// recorded for an intent the state already carries — with the phase that
// intent's item moves to — and at most one question, the one a workspace's
// refusal raises beside the outcome it goes with (fold, WorkspaceDecision).
//
// It is the one write admitted over MaxStateBytes that may grow the node, and
// the growth is bounded and self-clearing. An outcome is written once per
// intent (commitIntent refuses a second) and the node carries at most
// MaxIntents of them, so what one fold adds is a few dozen bytes per open
// attempt and a question of at most MaxQuestionRunes; the item whose attempt it
// ends is what the retention and the compaction then take. A fold is the whole
// of what the daemon does on such a node: a node over its cap plans no launch
// (OverCap in the plan), and what a cycle writes beside the fold is refused by
// this fence as it always was.
//
// The question rides in the same patch on purpose, and only the daemon's patch
// is admitted: an outcome that landed without the question beside it is an
// intent that has reported — openRunIDs skips it — so the refusal would never
// be folded again and the queue would carry on into it with no question and no
// line (O19, D2022 (a)).
func foldWrite(class Class, s State, ops []Op) bool {
	if class != Daemon {
		return false
	}
	folded, asked := false, false
	for _, op := range ops {
		switch {
		case op.Op == OpWorkItemUpsert && outcomesOnly(s, op.WorkItem):
			folded = true
		case op.Op == OpDecisionAdd && op.Decision != nil && !asked:
			asked = true
		default:
			return false
		}
	}
	return folded
}

// outcomesOnly reports whether one op records an outcome and nothing else: an
// intent the state already carries, unresolved, and the phase its item takes.
// Every other field of the op is refused, and the list is spelled out rather
// than derived so that a field added to WorkItemOp is one this refuses until
// somebody decides a fold writes it.
func outcomesOnly(s State, w *WorkItemOp) bool {
	if w == nil || w.Intent == nil || w.Intent.Outcome == nil ||
		w.Intent.declares() || w.Intent.Base != "" || w.Intent.TaskDigest != "" {
		return false
	}
	// A bump's fold also writes its bookkeeping, note and stop.
	bump := slices.ContainsFunc(s.Intents, func(it Intent) bool { return it.ID == w.Intent.ID && it.isBump() })
	if !bump && (w.Note != nil || w.ClearApproval != nil || w.Bump != nil) {
		return false
	}
	if w.Title != nil || w.Repo != nil || w.Recipe != nil || w.RigorTier != nil ||
		w.Spec != nil || w.Brief != nil || w.BriefSHA256 != nil || w.DependsOn != nil ||
		w.BodySHA256 != nil || w.PlanTask != nil || w.Hold != nil || w.RunID != nil ||
		w.SpentApprovalAt != nil || w.Attempts != nil || w.Escalation != nil ||
		w.External != nil || w.Adopted != nil ||
		w.Context != nil || w.Publish != nil || w.PublicationsFrom != nil || w.Footprint != nil ||
		w.LastMove != nil || w.Landing != nil && w.Landing.Step != "" && w.Landing.Step != LandStepCalledOff {
		return false
	}
	if _, ok := s.Item(w.ID); !ok {
		return false
	}
	for _, it := range s.Intents {
		if it.ID == w.Intent.ID {
			return it.Outcome == ""
		}
	}
	return false
}

// isCompactPatch reports whether p is the compaction patch: one op, and that op
// a compact. A compact travels alone — it replaces the whole document, so any
// op beside it would be applied and then thrown away by the compaction, and one
// document that means one change is the rule every op here already keeps.
func isCompactPatch(p Patch) bool {
	return len(p.Ops) == 1 && p.Ops[0].Op == OpCompact
}

func applyOp(s *State, op Op, a Actor) error {
	switch op.Op {
	case OpWorkItemUpsert:
		return applyUpsert(s, *op.WorkItem, a)
	case OpWorkItemApprove:
		return applyApprove(s, *op.Approve, a)
	case OpPlanApprove:
		return applyPlanApprove(s, *op.PlanApprove, a)
	case OpWorkItemInherit:
		return applyInherit(s, *op.Inherit, a)
	case OpWorkItemCancel:
		return applyCancel(s, *op.Cancel, a)
	case OpWorkItemArchive:
		return applyArchive(s, *op.Archive, a)
	case OpWorkItemLand:
		return applyLand(s, *op.Land, a)
	case OpDecisionAdd:
		return applyDecisionAdd(s, *op.Decision, a)
	case OpDecisionResolve:
		return applyDecisionResolve(s, *op.Resolve, a)
	case OpFactSet:
		return applyFactSet(s, *op.Fact, a)
	case OpFactDelete:
		return applyFactDelete(s, *op.Fact)
	case OpGoalSet:
		return applyGoalSet(s, *op.Goal, a)
	case OpCompact:
		return applyCompact(s, a)
	}
	return fmt.Errorf("%w: %q", ErrUnknownOp, safetext.OneLine(string(op.Op)))
}

// applyCompact replaces the state with its compaction: the deterministic drop
// of the history the node is over its target with, computed here rather than
// carried by the op so that two callers who ask for one get the same node.
// Apply's size fence accepts the result over target only when it strictly
// shrank, which is what makes the op a repair rather than a way around the
// target.
//
// The daemon and the person may send it — a session acting for the person
// included, because it only ever shrinks — and the decision agent may not, for
// the same reason it decides nothing: it proposes.
func applyCompact(s *State, a Actor) error {
	if !mayCompact(a.Class) {
		return fmt.Errorf("%w: a %s may not compact the state", ErrActorNotAllowed, a.Class)
	}
	next, _ := Compact(*s, a.Now, a.Unreferenced...)
	*s = next
	return nil
}

// blockNoteMark starts a note the daemon wrote on a blocked item, which goes when
// the item starts. It is taken off anyone else's note, an edited copy of the
// daemon's included, so a person's stays. shortcut: one an earlier release wrote
// has no mark, so it stays too until the next note.
const blockNoteMark = "daemon: "

// applyUpsert changes what the op carries and leaves the rest of the item
// alone. The declaration is what a session and a person write; the phase, the
// run id, the spent approval, the attempt count, the intent and the ladder's
// ledger are the daemon's, and an upsert carrying one of them from any other
// class is refused — otherwise a session could requeue an approved item, mark
// a dependency done, forge a spent approval or steer an item into rung 3,
// where a merge happens (G12).
func applyUpsert(s *State, op WorkItemOp, a Actor) error {
	// Holding an item and releasing one are the stop direction, like a cancel:
	// they are the person's, or a session's for them. The daemon moves phases
	// through the fields below and the decision agent proposes, and neither
	// pauses or releases an item — an agent that could clear a hold a session
	// placed would put back the work that session stopped, and one that could
	// set it would stop the plan's work, which is the power applyCancel refuses
	// it too.
	if op.Hold != nil && !mayActForAPerson(a.Class) {
		return fmt.Errorf("%w: a %s may not hold or release a work item, which is a person's or a session's", ErrActorNotAllowed, a.Class)
	}
	daemonOnly := op.Phase != nil || op.RunID != nil || op.SpentApprovalAt != nil || op.Attempts != nil ||
		op.Intent != nil || op.Escalation != nil || op.External != nil || op.Adopted != nil || op.Bump != nil || op.Landing != nil || op.LastMove != nil
	if daemonOnly && a.Class != Daemon {
		return fmt.Errorf("%w: a %s may not write a work item's phase, run id, spent approval, attempts, intent, escalation, external id, adoption, landing or last move", ErrActorNotAllowed, a.Class)
	}
	if op.ClearApproval != nil && a.Class != Daemon && !mayActForAPerson(a.Class) {
		return fmt.Errorf("%w: a %s may not take back an approval", ErrActorNotAllowed, a.Class)
	}
	if op.Footprint != nil && a.Class == DecisionAgent {
		return fmt.Errorf("%w: a %s may not write a footprint", ErrActorNotAllowed, a.Class)
	}
	i, exists := s.indexOf(op.ID)
	w := WorkItem{ID: op.ID, Phase: PhaseQueued, DependsOn: []string{}}
	if exists {
		w = s.WorkItems[i]
	}
	if !exists {
		for _, a := range s.Archived {
			if a.ID == w.ID {
				w.RunsKept = a.RunsKept
			}
		}
	}
	before := SpecDigest(w)

	if op.Title != nil {
		w.Title = cleanLine(*op.Title, MaxTitleRunes)
	}
	if op.Repo != nil {
		repo, err := task.CanonicalRepo(*op.Repo)
		if err != nil {
			return fmt.Errorf("%w: the repository %q is not owner/name", ErrInvalid, safetext.OneLine(*op.Repo))
		}
		w.Repo = repo
	}
	if op.Recipe != nil {
		w.Recipe = *op.Recipe
	}
	if op.RigorTier != nil {
		w.RigorTier = *op.RigorTier
	}
	if op.Spec != nil {
		// Stored as the label name is matched, lower-cased: the name a
		// session wrote and the name a tick labels with are one value,
		// shape-checked here rather than left for the syncer to skip.
		spec, ok := specName(*op.Spec)
		if !ok {
			return fmt.Errorf("%w: the spec %q is not a plan folder name", ErrInvalid, safetext.OneLine(*op.Spec))
		}
		w.Spec = spec
	}
	if op.External != nil {
		// Stored as written: the shape check above is the whole of what an
		// external id may be, and there is nothing to fold — the ingest builds
		// it from the names the App answers with, which are the canonical ones.
		w.External = *op.External
	}
	if op.BodySHA256 != nil {
		w.BodySHA256 = *op.BodySHA256
	}
	if op.PlanTask != nil {
		w.PlanTask = *op.PlanTask
	}
	if op.Brief != nil {
		w.Brief, w.BriefSHA256 = cleanText(*op.Brief, MaxBriefRunes), ""
	}
	if op.BriefSHA256 != nil {
		w.BriefSHA256 = *op.BriefSHA256
	}
	if op.DependsOn != nil {
		w.DependsOn = copyOf(*op.DependsOn)
	}
	if op.Context != nil {
		w.Context = canonicalContext(*op.Context)
	}
	if op.Publish != nil {
		w.Publish = append([]string(nil), *op.Publish...)
	}
	if op.PublicationsFrom != nil {
		w.PublicationsFrom = append([]string(nil), *op.PublicationsFrom...)
	}
	if op.Hold != nil {
		// Written as the item's hold fact, which is where a reader that does not
		// model a hold carries it too: the pause is a person's, or a session's
		// for one, and the class fence above is why. It is not digested, so
		// setting or clearing it leaves an approval where it is, and it is not a
		// phase, so it moves the item nowhere.
		if err := writeHold(s, w.ID, *op.Hold, a); err != nil {
			return err
		}
	}

	if SpecDigest(w) != before {
		// The person approved the spec they read. An edit makes this another
		// spec, so the approval is off — one digest covers every declarative
		// field, and this is the only place that has to remember it.
		s.revoke(&w)
	}

	if op.Phase != nil {
		if exists && !s.CanMove(w.Phase, *op.Phase) {
			return fmt.Errorf("%w: %s may not move to %s", ErrInvalid, w.Phase, *op.Phase)
		}
		w.Phase = *op.Phase
		if w.Phase.Done() {
			// A standing approval never outlives the item it approves: a
			// finished item left with one is one a later tick could relaunch.
			s.revoke(&w)
		}
	}
	if op.Note != nil {
		// Set once the phase is known: a blocked item's says who wrote it.
		note := *op.Note
		if a.Class == Daemon && w.Phase == PhaseBlocked && note != "" {
			note = blockNoteMark + note
		}
		w.Note = cleanText(note, MaxNoteRunes)
		if a.Class != Daemon {
			for strings.HasPrefix(w.Note, blockNoteMark) {
				w.Note = strings.TrimPrefix(w.Note, blockNoteMark)
			}
		}
	}
	if op.RunID != nil {
		w.RunID = *op.RunID
	}
	if op.SpentApprovalAt != nil {
		at := stamp(*op.SpentApprovalAt)
		w.SpentApprovalAt = &at
		w.SpentApprovalBy = ""
	}
	if op.Attempts != nil {
		w.Attempts = *op.Attempts
	}
	if op.Adopted != nil {
		w.Adopted = *op.Adopted
	}
	if op.ClearApproval != nil && *op.ClearApproval {
		// A stop is a write that leaves nothing for a plan to start
		// (stalledStop, D3623): it is not an edit, so the digest rule above has
		// not taken the approval off, and a stop that left it standing is one
		// nextAttempt would launch the follow-up from. What opens another
		// attempt is a person's new approval.
		s.revoke(&w)
	}
	if op.Bump != nil {
		b := *op.Bump
		w.Bump = &b
	}
	if op.Footprint != nil {
		if a.Class != Person && s.split(w) && !slices.Equal(*op.Footprint, w.Footprint) {
			return fmt.Errorf("%w: %q is split, and its footprint is what its pieces may touch", ErrActorNotAllowed, safetext.OneLine(w.ID))
		}
		w.Footprint = slices.Clone(*op.Footprint)
	}
	if op.Landing != nil {
		w.Landing = nil
		if op.Landing.Step != "" {
			w.Landing = &Landing{Step: op.Landing.Step, At: stamp(op.Landing.At)}
		}
	}
	if m := op.LastMove; m != nil {
		w.LastMove = &LastMove{Move: m.Move, At: stamp(m.At), HeadSHA: m.HeadSHA}
	}
	if op.Intent != nil {
		if err := commitIntent(s, &w, *op.Intent, a); err != nil {
			return err
		}
	}
	if op.Escalation != nil {
		if w.Escalation == nil && op.Escalation.OuterAttempts > 0 || w.Escalation != nil && op.Escalation.OuterAttempts > w.Escalation.OuterAttempts {
			spendRun(s, &w)
		}
		if err := appendEscalation(&w, *op.Escalation); err != nil {
			return err
		}
	}

	if exists {
		s.WorkItems[i] = w
		return nil
	}
	if w.Title == "" || w.Repo == "" || w.Recipe == "" || w.RigorTier == "" || w.Brief == "" {
		return fmt.Errorf("%w: a new work item carries a title, a repository, a recipe, a rigor tier and a brief", ErrInvalid)
	}
	s.WorkItems = append(s.WorkItems, w)
	return nil
}

// commitIntent records the attempt a launch is for, or how an attempt ended.
// The declaration is the whole of intent-first (D1231): the run id is minted
// before anything starts and committed here with the digest of the spec being
// launched and the At of the approval it spends, so a daemon that dies before
// the start re-issues the same launch instead of minting a second one.
//
// It is also the whole of the retry rule. An attempt may only be the next one
// under the approval, the launch spec must be the one that approval covers, and
// the retry spends it: Approved is cleared and SpentApprovalAt is set in this
// same write, while the first attempt clears nothing. That keeps the blind retry
// at one, since a plan starts only what a standing approval covers. What the
// task's limit leaves past the retry (runsLeft) is committed under the spent
// approval, by the daemon's own move alone.
//
// A bump (one carrying a release_bump), a rebase, a review, a judge and a
// landing go beside the item's work and are commitBeside's instead.
//
// A declaration is refused unless the item is queued and no attempt of it is
// still in flight: an intent is the record of a run, so one without an outcome
// is a run that has not reported, and a second attempt under it would spend an
// allowance, clear an approval and overwrite a run id that belong to the run
// already going.
func commitIntent(s *State, w *WorkItem, op IntentOp, a Actor) error {
	attempt := IntentAttempt(op.ID)
	if IntentItem(op.ID) != w.ID || attempt < 1 {
		return fmt.Errorf("%w: the intent id %q is not \"<item>:<attempt>\" for this item", ErrInvalid, safetext.OneLine(op.ID))
	}
	for j := range s.Intents {
		if s.Intents[j].ID != op.ID {
			continue
		}
		if s.Intents[j].renewedBy(op) {
			if w.RunID == s.Intents[j].RunID {
				w.RunID = *op.RunID
			}
			// A new claim window: the new run starts now.
			s.Intents[j].RunID, s.Intents[j].At = *op.RunID, stamp(a.Now)
			s.Intents[j].Base, s.Intents[j].TaskDigest = op.Base, op.TaskDigest
			return nil
		}
		names := op.Base != "" || op.TaskDigest != ""
		if op.declares() || names && (op.Outcome != nil || s.Intents[j].Outcome != "" || s.Intents[j].TaskDigest != "") {
			return fmt.Errorf("%w: the intent %q is declared once, and re-declaring it would mint a second launch under it", ErrIntentDeclared, safetext.OneLine(op.ID))
		}
		if op.Outcome == nil && op.TaskDigest == "" {
			return fmt.Errorf("%w: the intent %q carries neither a declaration nor an outcome", ErrInvalid, safetext.OneLine(op.ID))
		}
		if s.Intents[j].Outcome != "" {
			return fmt.Errorf("%w: the intent %q already ended %s", ErrIntentDeclared, safetext.OneLine(op.ID), s.Intents[j].Outcome)
		}
		if names {
			s.Intents[j].Base, s.Intents[j].TaskDigest = op.Base, op.TaskDigest
			return nil
		}
		s.Intents[j].Outcome = *op.Outcome
		return nil
	}
	if op.RunID == nil || op.SpecDigest == nil || op.ApprovalAt == nil {
		return fmt.Errorf("%w: a declared intent carries the run id minted for it, the digest of the spec and the At of the approval it spends", ErrInvalid)
	}
	if op.Outcome != nil {
		return fmt.Errorf("%w: an intent is declared before the run reports anything", ErrInvalid)
	}
	if op.ReleaseBump != nil && (op.Kind == "" || op.Kind == IntentFollowUp) {
		if op.PR <= 0 || len(op.ReleaseBump) == 0 {
			return fmt.Errorf("%w: a bump's intent carries both its pull request and its release_bump", ErrInvalid)
		}
		return commitBeside(s, w, op, a, "bump", PhaseReview)
	}
	switch op.Kind {
	case IntentRebase, IntentReview, IntentJudge, IntentLand:
		if op.PR <= 0 || op.ReleaseBump != nil {
			return fmt.Errorf("%w: a %s's intent names its pull request and bumps nothing", ErrInvalid, op.Kind)
		}
		if op.Kind != IntentLand && (op.Base == "" || op.TaskDigest == "") {
			return fmt.Errorf("%w: a %s's intent names the base and the digest of the task stored for it", ErrInvalid, op.Kind)
		}
		from := []Phase{PhaseReview}
		if op.Kind == IntentJudge {
			// The judge is what picks the next move of a stopped item.
			from = append(from, PhaseFailed, PhaseBlocked)
		}
		return commitBeside(s, w, op, a, string(op.Kind), from...)
	}
	if op.ReleaseBump != nil || op.Kind == IntentRun && op.PR != 0 || op.Kind == IntentFollowUp && op.PR <= 0 {
		return fmt.Errorf("%w: a follow-up's intent names its pull request, and a run's names none and bumps nothing", ErrInvalid)
	}
	at, ok := ladderCoveredAt(*w)
	if !ok || w.Approved == nil && !counted(*w) {
		return fmt.Errorf("%w: %q has no standing approval, and a cycle launches nothing else", ErrActorNotAllowed, w.ID)
	}
	if !at.Equal(*op.ApprovalAt) {
		return fmt.Errorf("%w: the intent spends the approval from %s and the one standing is from %s", ErrDigestMismatch, stamp(*op.ApprovalAt).Format(time.RFC3339), at.Format(time.RFC3339))
	}
	if next := attemptsCommitted(*s, w.ID) + 1; attempt != next {
		return fmt.Errorf("%w: attempt %d is being declared and the item's next attempt is %d", ErrInvalid, attempt, next)
	}
	if runsLeft(*s, *w) == 0 {
		return noRunsLeft(*s, *w)
	}
	if covered, ok := ladderCoveredDigest(*s, *w, at); !ok || covered != *op.SpecDigest || SpecDigest(*w) != *op.SpecDigest {
		return fmt.Errorf("%w: the launch spec is not the one the approval covers, so nothing may start under it", ErrDigestMismatch)
	}
	// One attempt at a time, started from queued and nowhere else. The phase
	// table alone would not say so — running may move to itself — and an
	// attempt declared over a run in flight would take the retry's allowance,
	// clear the approval that covers it and overwrite the run id of a run that
	// is still going. failed and blocked reach queued first, which is the path
	// the retry takes.
	if w.Phase != PhaseQueued {
		return fmt.Errorf("%w: the item is %s, and an attempt starts from %s", ErrInvalid, w.Phase, PhaseQueued)
	}
	if open := openIntent(s.Intents, w.ID); open != "" {
		return fmt.Errorf("%w: the attempt %s has not reported how it went, and one run at a time carries an item", ErrInvalid, safetext.OneLine(open))
	}
	under := AttemptsUnder(*s, w.ID, at)
	appendIntent(s, op, at, a)
	if w.Bump != nil && (!w.Bump.Bumped || len(op.PublicationInputs) > 0) {
		// A pinned attempt takes the prerelease again, so its bump starts over.
		w.Bump = nil
	}
	w.RunID = *op.RunID
	w.Attempts = attempt
	w.Phase = PhaseRunning
	if under+1 >= ApprovalAttempts {
		w.spendApproval()
	}
	spendRun(s, w)
	return nil
}

func appendIntent(s *State, op IntentOp, approvalAt time.Time, a Actor) {
	s.Intents = append(s.Intents, Intent{
		ID:         op.ID,
		RunID:      *op.RunID,
		SpecDigest: *op.SpecDigest,
		ApprovalAt: approvalAt,
		At:         stamp(a.Now),

		Context:           slices.Clone(op.Context),
		PublicationInputs: slices.Clone(op.PublicationInputs),
		PR:                op.PR,
		ReleaseBump:       slices.Clone(op.ReleaseBump),
		Kind:              op.Kind,
		Engine:            op.Engine,
		Base:              op.Base,
		TaskDigest:        op.TaskDigest,
	})
}

// commitBeside records what goes beside the item's work on its pull request: a
// bump, a rebase, a review, a judge or a landing. It runs under the approval
// standing or spent, as a ladder run does, and leaves the item in its phase. It
// takes none of the plan's two attempts but one of the task's runs, except a
// landing, which starts no run, and a bump under an approval from before the
// limit, which keeps what it covered. The item's run_id stays the run that
// opened the pull request: the merge read finds the number there, and a run
// that never starts would otherwise lose it.
func commitBeside(s *State, w *WorkItem, op IntentOp, a Actor, what string, from ...Phase) error {
	at, ok := ladderCoveredAt(*w)
	if !ok {
		return fmt.Errorf("%w: %q was never approved, or its approval was cleared", ErrActorNotAllowed, w.ID)
	}
	if !at.Equal(*op.ApprovalAt) {
		return fmt.Errorf("%w: the %s names the approval from %s and the item's is from %s", ErrDigestMismatch, what, stamp(*op.ApprovalAt).Format(time.RFC3339), at.Format(time.RFC3339))
	}
	if covered, ok := ladderCoveredDigest(*s, *w, at); !ok || covered != *op.SpecDigest || SpecDigest(*w) != covered {
		return fmt.Errorf("%w: the launch spec is not the one the approval covers, so nothing may start under it", ErrDigestMismatch)
	}
	if next := attemptsCommitted(*s, w.ID) + 1; IntentAttempt(op.ID) != next {
		return fmt.Errorf("%w: attempt %d is being declared and the item's next attempt is %d", ErrInvalid, IntentAttempt(op.ID), next)
	}
	if !slices.Contains(from, w.Phase) {
		return fmt.Errorf("%w: the item is %s, and a %s starts from %s", ErrInvalid, w.Phase, what, from[0])
	}
	if open := openIntent(s.Intents, w.ID); open != "" {
		return fmt.Errorf("%w: the attempt %s has not reported how it went, and one run at a time carries an item", ErrInvalid, safetext.OneLine(open))
	}
	runs := op.Kind != IntentLand
	if runs && runsLeft(*s, *w) == 0 && (op.ReleaseBump == nil || counted(*w)) {
		return noRunsLeft(*s, *w)
	}
	appendIntent(s, op, at, a)
	w.Attempts = IntentAttempt(op.ID)
	if op.Kind == IntentReview {
		// What a person was asked before it is asked anew once it ends.
		w.Landing = nil
	}
	if runs {
		spendRun(s, w)
	}
	return nil
}

// appendEscalation writes the ledger the op carries, and refuses anything but
// an append. The transitions already on the item must be the first ones the op
// carries, in order: a transition that happened is not rewritten, not
// reordered and not dropped, and the rung and the run count only move forward.
// That is the whole of the ledger's append-only rule, and it is here rather
// than in the validator because it is a question about the item the op lands
// on: the same block is a first write on one item and a rewrite on another.
//
// The block is copied, so the state never shares a slice with the patch a
// caller still holds.
func appendEscalation(w *WorkItem, next Escalation) error {
	held := w.Escalation
	if held != nil {
		if len(next.Transitions) < len(held.Transitions) {
			return fmt.Errorf("%w: the ledger of %q carries %d transitions and the patch carries %d, and a ledger is appended to and never rewritten", ErrInvalid, safetext.OneLine(w.ID), len(held.Transitions), len(next.Transitions))
		}
		for i, was := range held.Transitions {
			if next.Transitions[i] != was {
				return fmt.Errorf("%w: the transition %d of %q's ledger is not the one the patch carries, and a transition that happened is not rewritten", ErrInvalid, i+1, safetext.OneLine(w.ID))
			}
		}
		if next.Rung.Rank() < held.Rung.Rank() {
			return fmt.Errorf("%w: the ledger of %q is at %s and the patch moves it back to %s, and a rung passed is a rung spent", ErrInvalid, safetext.OneLine(w.ID), held.Rung, next.Rung)
		}
		if next.OuterAttempts < held.OuterAttempts {
			return fmt.Errorf("%w: the ledger of %q counts %d ladder runs and the patch counts %d", ErrInvalid, safetext.OneLine(w.ID), held.OuterAttempts, next.OuterAttempts)
		}
	}
	block := next
	block.Transitions = copyOf(next.Transitions)
	w.Escalation = &block
	return nil
}

// ItemRunningError refuses an approval of an item a run is going for: it would
// give that run's item a fresh allowance of attempts.
// Twin is the item of the same plan task that has the run, when it is not ID.
type ItemRunningError struct{ ID, Twin string }

func (e *ItemRunningError) Error() string {
	if e.Twin != "" {
		return safetext.OneLine(e.Twin) + " is running the task of " + safetext.OneLine(e.ID) + ": approve it again if that run fails"
	}
	return safetext.OneLine(e.ID) + " is already running: approve it again if it fails"
}

// Approvable refuses an item no approval may land on now.
func Approvable(s State, w WorkItem) error {
	if w.Phase == PhaseRunning {
		return &ItemRunningError{ID: w.ID}
	}
	if twin, ok := twinRunning(s, w); ok {
		return &ItemRunningError{ID: w.ID, Twin: twin.ID}
	}
	for _, p := range s.piecesOf(w.ID) {
		if _, open := openIntentOf(s, p.ID); open || p.Phase == PhaseRunning {
			return &ItemRunningError{ID: w.ID, Twin: p.ID}
		}
	}
	if parent, _ := s.Item(w.SplitFrom); w.SplitFrom != "" && !s.split(parent) {
		return fmt.Errorf("%w: %s is a piece of %s, which is no longer split: approve that one", ErrInvalid, safetext.OneLine(w.ID), safetext.OneLine(w.SplitFrom))
	}
	return nil
}

// applyApprove is the go for an item: a person's, and a session's acting for
// one (D1225 as amended 2026-11-29). The op carries the digest the approver
// was shown and it must be the item's digest now: the approval binds the spec
// that was read, not whatever the item has become since, so editing the spec
// revokes it and the next approver sees what changed. Once the runs of an
// approval are used up, only a person gives the next one (owner, 2027-01-01).
func applyApprove(s *State, op ApproveOp, a Actor) error {
	if !mayActForAPerson(a.Class) {
		return fmt.Errorf("%w: a %s may not approve a work item", ErrActorNotAllowed, a.Class)
	}
	if a.Name == "" {
		return fmt.Errorf("%w: an approval names the person who gave it", ErrInvalid)
	}
	i, ok := s.indexOf(op.ID)
	if !ok {
		return fmt.Errorf("%w: no work item %q", ErrNotFound, safetext.OneLine(op.ID))
	}
	if err := Approvable(*s, s.WorkItems[i]); err != nil {
		return err
	}
	if a.Class != Person {
		if refused := needsOwner(*s, s.WorkItems[i]); refused != nil {
			return refused
		}
	}
	if got := SpecDigest(s.WorkItems[i]); got != op.SpecDigest {
		return fmt.Errorf("%w: the item's spec digest is %s and the approval carries %s: read the item again and approve what it says now", ErrDigestMismatch, got, op.SpecDigest)
	}
	approve(s, &s.WorkItems[i], a)
	return nil
}

// approve puts a's approval on w as it stands now. The spent marker belongs to
// the approval it was spent on, so a new one clears it. What a new approval gets
// is a fresh allowance: the two attempts read off the intents stamped with its
// own At (AttemptsUnder), and, from a person or for the first time, the project's
// limit as it is now. A session's goes on with the count there was. At version 9
// there is no room for the limit, so the approval keeps two runs, also after the
// node is raised.
func approve(s *State, w *WorkItem, a Actor) {
	left, goesOn := countLeft(*s, *w)
	shared := onParentsCount(*w)
	s.endPieces(w, pieceEnded)
	w.Approved = &Approval{
		By:         cleanLine(a.Name, MaxActorNameRunes),
		At:         stamp(a.Now),
		SpecDigest: SpecDigest(*w),
		Attempts:   ApprovalAttempts,
	}
	w.SpentApprovalAt, w.SpentApprovalBy, w.RunsLeft, w.RunsKept = nil, "", nil, nil
	if s.SchemaVersion >= 10 && (a.Class == Person || !shared) {
		n := int(a.RunsPerTask.Effective())
		if a.Class != Person && goesOn {
			n = min(n, left)
		}
		w.RunsLeft = &n
	}
	reopenBump(w)
}

// reopenBump returns to review an item a bump blocked, when a person approves
// it again: its pull request is open, so it is bumped, never run afresh (D4955).
func reopenBump(w *WorkItem) {
	if w.Bump == nil || (w.Phase != PhaseBlocked && w.Phase != PhaseQueued) {
		return
	}
	w.Phase = PhaseReview
	if !w.Bump.Bumped {
		w.Bump = nil
	}
}

// applyCancel stops an item nothing is running: queued, failed, blocked, or
// landing, or running under an attempt the caller read as over (Actor.EndedRuns) —
// the moves CanMoveTo already allows into cancelled — land as cancelled with
// the reason they were stopped for, recorded where an archive's outcome goes,
// and a later work_item_archive takes the item out of the work list.
//
// It is the stop direction only, like applyArchive: it starts nothing, requeues
// nothing and revokes nothing a person approved. An item a run is in flight for
// is refused by name rather than cancelled under the run — the run is the thing
// to stop, and `fugaro cancel` stops it — and an item already finished is
// refused because there is nothing left to stop. A session lands it for the
// person whose credentials it holds; the decision agent may not, for the same
// reason it decides nothing: it proposes.
//
// The phase write is why this is an op of its own rather than an upsert: a
// session may not set a phase (applyUpsert), and a stop that can only be typed
// by a person at a terminal is a stop nobody can make from the session where
// the stale item was found.
func applyCancel(s *State, op CancelOp, a Actor) error {
	if !mayActForAPerson(a.Class) {
		return fmt.Errorf("%w: a %s may not cancel a work item", ErrActorNotAllowed, a.Class)
	}
	i, ok := s.indexOf(op.ID)
	if !ok {
		return fmt.Errorf("%w: no work item %q", ErrNotFound, safetext.OneLine(op.ID))
	}
	reason := cleanLine(op.Reason, MaxOutcomeRunes)
	if reason == "" {
		return fmt.Errorf("%w: a cancelled work item carries why it was stopped", ErrInvalid)
	}
	w := s.WorkItems[i]
	switch w.Phase {
	case PhaseQueued, PhaseFailed, PhaseBlocked:
	case PhaseRunning, PhaseReview:
		if it, open := openIntentOf(*s, w.ID); open && it.Kind == IntentLand {
			// It may have merged. The landing stays open, so the daemon asks the
			// host, merges nothing more and says done where it did.
			break
		}
		// The attempt stays open: the daemon records how it ended, or abandons
		// one that never started, and never starts a finished item's again.
		if _, it, ok := s.RunningAttempt(w.ID); ok && slices.Contains(a.EndedRuns, it.RunID) {
			if slices.Contains(a.LostRuns, it.RunID) {
				for n := range s.Intents {
					if s.Intents[n].ID == it.ID {
						s.Intents[n].Outcome = OutcomeCancelled
					}
				}
			}
			break
		}
		if w.Phase == PhaseReview {
			return fmt.Errorf("%w: %q is in review: merge or close its pull request, and the daemon settles it", ErrInvalid, safetext.OneLine(w.ID))
		}
		return fmt.Errorf("%w: %q is %s and a run is in flight: stop the run with `fugaro cancel`", ErrInvalid, safetext.OneLine(w.ID), w.Phase)
	default:
		return fmt.Errorf("%w: %q is already %s, and there is nothing to stop", ErrInvalid, safetext.OneLine(w.ID), w.Phase)
	}
	// A cancelled item may go, and an approval left standing would be one
	// nextAttempt could still launch under: the same clearing the daemon's own
	// phase write to a Done phase does (applyUpsert).
	w.Phase = PhaseCancelled
	s.revoke(&w)
	w.Note = reason
	s.WorkItems[i] = w
	// The item is stopped for good, so a pause on it has nothing left to hold.
	dropHold(s, w.ID)
	return nil
}

// RunningAttempt is a running item's open attempt.
func (s State) RunningAttempt(id string) (WorkItem, Intent, bool) {
	w, ok := s.Item(id)
	if !ok || w.Phase != PhaseRunning {
		return WorkItem{}, Intent{}, false
	}
	it, open := openIntentOf(s, id)
	return w, it, open
}

// applyArchive moves an item out of the work list. What may leave is what
// archivable says may, so retention and this op agree on every item, and the
// refusal a caller gets names the reason: a phase that is not finished, a run
// in flight, an approval still standing, or something still in the list that
// names it. The run in flight is not the same question as the phase — an item
// the daemon moved to cancelled under an attempt that has not reported is one
// a run is still going in, and archiving it would take the run id, and the
// phase the outcome lands in, away with it. It cannot start anything: what it
// can do is stop work, which is the direction a session should be able to
// push.
func applyArchive(s *State, op ArchiveOp, a Actor) error {
	i, ok := s.indexOf(op.ID)
	if !ok {
		return fmt.Errorf("%w: no work item %q", ErrNotFound, safetext.OneLine(op.ID))
	}
	outcome := cleanLine(op.Outcome, MaxOutcomeRunes)
	if outcome == "" {
		return fmt.Errorf("%w: an archived work item carries how it ended", ErrInvalid)
	}
	w := s.WorkItems[i]
	if err := archivable(s.WorkItems, s.Intents, w); err != nil {
		return err
	}
	s.Archived = append(s.Archived, Archived{ID: w.ID, Outcome: outcome, At: stamp(a.Now), RunsKept: s.keeps(w)})
	s.WorkItems = append(s.WorkItems[:i], s.WorkItems[i+1:]...)
	dropHold(s, w.ID)
	return nil
}

// applyDecisionAdd writes a question. Adding one takes no class — the daemon
// and its agents ask people things, and a person reads them — with two
// exceptions, both names rather than questions:
//
//   - the breaker's own prefix is the daemon's, because a decision carrying it
//     stops every spawn on the node until a person resolves it (BreakerOpen,
//     which the plan refuses over);
//   - the call ledger's prefix is the daemon's, because every reader that shows
//     a person the decisions reads a record carrying it as the loop's own
//     bookkeeping and leaves it out of what it prints and out of what it caches
//     (DecisionCallID, and Summarize, which filters it) — so a question written
//     under that name by anyone else would be a question nobody is shown.
//
// A read of the state cannot tell who wrote a decision, so the class has to be
// settled here: the pause would be anyone's to raise and a real question
// anyone's to hide (D1241 leaves the node writable by whoever holds the
// person's credential, which is what makes the class the fence rather than the
// credential).
func applyDecisionAdd(s *State, op DecisionOp, a Actor) error {
	if _, ok := s.Decision(op.ID); ok {
		return fmt.Errorf("%w: the decision %q is already there", ErrInvalid, safetext.OneLine(op.ID))
	}
	if a.Class != Daemon && strings.HasPrefix(op.ID, BreakerDecisionID+"-") {
		return fmt.Errorf("%w: a %s actor asked the breaker's question in %q, and the pause it carries is the daemon's to raise", ErrActorNotAllowed, a.Class, safetext.OneLine(op.ID))
	}
	if a.Class != Daemon && strings.HasPrefix(op.ID, DecisionCallID) {
		return fmt.Errorf("%w: a %s actor asked a question under %q, and a decision named for the call ledger is one no reader shows", ErrActorNotAllowed, a.Class, safetext.OneLine(op.ID))
	}
	if a.Class != Daemon && strings.HasPrefix(op.ID, overduePrefix) {
		return fmt.Errorf("%w: a %s actor asked a question under %q, and the daemon closes those itself", ErrActorNotAllowed, a.Class, safetext.OneLine(op.ID))
	}
	question := cleanText(op.Question, MaxQuestionRunes)
	if question == "" {
		return fmt.Errorf("%w: a decision carries the question it asks", ErrInvalid)
	}
	s.Decisions = append(s.Decisions, Decision{
		ID:        op.ID,
		Question:  question,
		WaitingOn: op.WaitingOn,
		At:        stamp(a.Now),
	})
	return nil
}

// applyDecisionResolve closes a question. The class the decision waits on is
// the class that may close it, and a person may close any of them — since the
// others' answers are a person's to overrule — as may a session, which acts
// for the person whose credentials it holds (D1225 as amended 2026-11-29). The
// answer's actor is checked against the decision rather than taken on the
// patch's word. The questions the daemon closes that do not wait on it are an
// earlier release's (RetiredQuestion) and the sweep's own (OverdueQuestion).
func applyDecisionResolve(s *State, op ResolveOp, a Actor) error {
	i := -1
	for j, d := range s.Decisions {
		if d.ID == op.ID {
			i = j
			break
		}
	}
	if i < 0 {
		return fmt.Errorf("%w: no decision %q", ErrNotFound, safetext.OneLine(op.ID))
	}
	d := s.Decisions[i]
	if d.Resolved() {
		return fmt.Errorf("%w: the decision %q was closed at %s", ErrInvalid, safetext.OneLine(d.ID), d.ResolvedAt.Format(time.RFC3339))
	}
	if !mayActForAPerson(a.Class) && a.Class != d.WaitingOn.Class() && !(a.Class == Daemon && (RetiredQuestion(d.ID) || OverdueQuestion(d.ID))) {
		return fmt.Errorf("%w: the decision %q waits on a %s and a %s answered", ErrActorNotAllowed, safetext.OneLine(d.ID), d.WaitingOn, a.Class)
	}
	answer := cleanText(op.Answer, MaxAnswerRunes)
	if answer == "" {
		return fmt.Errorf("%w: a closed decision carries what was decided", ErrInvalid)
	}
	at := stamp(a.Now)
	d.Answer = answer
	d.By = a.Class
	d.ResolvedAt = &at
	s.Decisions[i] = d
	return nil
}

func applyFactSet(s *State, op FactOp, a Actor) error {
	if err := notAHoldFact(op.Key); err != nil {
		return err
	}
	value := cleanLine(op.Value, MaxFactValueRunes)
	if value == "" {
		return fmt.Errorf("%w: a fact carries a value, and deleting one is fact_delete", ErrInvalid)
	}
	if s.Facts == nil {
		s.Facts = map[string]Fact{}
	}
	s.Facts[op.Key] = Fact{Value: value, By: a.Class}
	return nil
}

func applyFactDelete(s *State, op FactOp) error {
	if err := notAHoldFact(op.Key); err != nil {
		return err
	}
	if _, ok := s.Facts[op.Key]; !ok {
		return fmt.Errorf("%w: no fact %q", ErrNotFound, safetext.OneLine(op.Key))
	}
	delete(s.Facts, op.Key)
	return nil
}

// notAHoldFact refuses the key of a hold through the two op kinds that take a
// fact by name. A hold is an item's, and its key is one a reader outside the
// daemon acts on: writing it here would set or clear a pause without naming the
// item it pauses, and without the class fence applyUpsert keeps for it.
func notAHoldFact(key string) error {
	if strings.HasPrefix(key, HoldFactPrefix) {
		return fmt.Errorf("%w: %q is a work item's hold, and work_item_upsert carrying hold writes it", ErrInvalid, safetext.OneLine(key))
	}
	return nil
}

// writeHold sets or clears the item's pause. It is the hold fact and nothing
// else: the item is not touched, which is why holding one that is approved
// leaves the approval standing and releasing it needs no new one.
//
// The key is the item's id under the prefix the readers go by (HoldFactKey), so
// an id too long to key is refused rather than written — the fact would fail
// the key's own shape and take the whole node down with it.
func writeHold(s *State, id string, hold bool, a Actor) error {
	key := HoldFactKey(id)
	if !hold {
		delete(s.Facts, key)
		return nil
	}
	if !idRE.MatchString(key) {
		return fmt.Errorf("%w: %q is too long to hold, a hold's key being hold_<id>", ErrInvalid, safetext.OneLine(id))
	}
	if s.Facts == nil {
		s.Facts = map[string]Fact{}
	}
	s.Facts[key] = Fact{Value: holdFactValue, By: a.Class}
	return nil
}

// dropHold forgets the pause on an item that is leaving the work list. A hold
// never stops an archive — it is not what archivable asks — but the fact names
// one item, and one left behind is a key a later item could be handed.
func dropHold(s *State, id string) {
	delete(s.Facts, HoldFactKey(id))
}

// applyGoalSet writes the standing aim. Only a person's own word sets it, and
// a session's patch carries that word (D1225 as amended 2026-11-29).
func applyGoalSet(s *State, op GoalOp, a Actor) error {
	if !mayActForAPerson(a.Class) {
		return fmt.Errorf("%w: a %s may not set the goal", ErrActorNotAllowed, a.Class)
	}
	goal := cleanText(op.Goal, MaxGoalRunes)
	if goal == "" {
		return fmt.Errorf("%w: a goal carries what the loop is for", ErrInvalid)
	}
	s.Goal = goal
	return nil
}

// mayActForAPerson reports whether a class lands the ops a person's own word
// carries: a person, and a session acting for the person whose credentials it
// holds (D1225 as amended 2026-11-29), but for an item whose runs are used up
// (RunsSpentError). The daemon and the decision agent act
// with nobody watching, so neither approves work, sets the goal, or closes a
// question a person has to answer — the daemon's own cycle never approves what
// it filed (D1226), and the decision agent proposes rather than decides.
func mayActForAPerson(c Class) bool { return c == Person || c == Session }

// mayCompact reports whether a class may send a compact op: the daemon's own
// tick, and a person or a session acting for one. A compaction only shrinks —
// Apply refuses one that does not — so there is nothing a session could use it
// to change that it could not write directly; the decision agent may not, and
// the reason is the one it decides nothing by.
func mayCompact(c Class) bool { return c == Daemon || mayActForAPerson(c) }

// indexOf finds a work item's place in the state.
func (s State) indexOf(id string) (int, bool) {
	for i, w := range s.WorkItems {
		if w.ID == id {
			return i, true
		}
	}
	return 0, false
}
