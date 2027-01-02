package orchestrator

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// counted reports whether w's approval stored a limit, or is one a split passed
// on. Any other approval covers ApprovalAttempts runs, as it did when given.
func counted(w WorkItem) bool { return w.RunsLeft != nil || w.SplitFrom != "" }

// runsLeft is how many runs of any kind w's approval still covers. A piece has
// its parent's count, until a person approves the piece itself; with no parent
// to ask it has none.
func runsLeft(s State, w WorkItem) int {
	if w.RunsLeft == nil && w.SplitFrom != "" {
		w, _ = s.Item(w.SplitFrom)
	}
	switch {
	case w.RunsLeft != nil:
		return *w.RunsLeft
	case w.SplitFrom != "" || w.Approved == nil:
		return 0
	}
	n := ApprovalAttempts
	for _, it := range s.Intents {
		if IntentItem(it.ID) == w.ID && it.ApprovalAt.Equal(w.Approved.At) && it.Kind != IntentLand && !it.isBump() {
			n--
		}
	}
	return max(0, n)
}

// spendRun takes one run off the count w is on. The last one spends every
// approval on that count, so that nothing plans a run from one.
func spendRun(s *State, w *WorkItem) {
	h := w
	if w.RunsLeft == nil {
		i, ok := s.indexOf(w.SplitFrom)
		if !ok {
			return
		}
		h = &s.WorkItems[i]
	}
	if h.RunsLeft == nil {
		return
	}
	n := max(0, *h.RunsLeft-1)
	h.RunsLeft = &n
	if h.RunsKept != nil {
		k := max(0, *h.RunsKept-1)
		h.RunsKept = &k
	}
	if n > 0 {
		return
	}
	w.spendApproval()
	h.spendApproval()
	w.RunsKept, h.RunsKept = new(int), new(int)
	for i := range s.WorkItems {
		if p := &s.WorkItems[i]; p.SplitFrom == h.ID && onParentsCount(*p) {
			p.spendApproval()
			p.RunsKept = new(int)
		}
	}
}

// spendApproval turns a standing approval into the spent one: what it still
// covers is no longer a plan's to start.
func (w *WorkItem) spendApproval() {
	if a := w.Approved; a != nil {
		at := a.At
		w.SpentApprovalAt, w.SpentApprovalBy, w.Approved = &at, a.By, nil
	}
}

// revoke takes the approval off, and with it the runs it had left, for the item
// and for every piece it was split into: a piece's approval is the parent's.
func (s *State) revoke(w *WorkItem) {
	if !onParentsCount(*w) {
		w.RunsKept = s.keeps(*w)
	}
	w.Approved = nil
	if counted(*w) {
		w.RunsLeft = new(int)
	}
	s.endPieces(w, pieceEnded)
}

// RunsSpentError refuses an approval only a person may give: of an item whose
// runs are used up, or a first one of an item whose plan task Twin has run.
type RunsSpentError struct{ ID, Twin string }

func (e *RunsSpentError) Error() string {
	if e.Twin != "" {
		return safetext.OneLine(e.Twin) + " has run the task of " + safetext.OneLine(e.ID) + ": only a person approves it"
	}
	return safetext.OneLine(e.ID) + " used up its runs: only a person approves it again"
}

func (e *RunsSpentError) Unwrap() error { return ErrActorNotAllowed }

// onParentsCount reports whether w is a piece with no count of its own, also
// after it lost its approval.
func onParentsCount(w WorkItem) bool {
	return w.SplitFrom != "" && w.RunsKept == nil && (w.RunsLeft == nil || *w.RunsLeft == 0)
}

// countLeft is what is left of the count w is on, or was on when it lost its
// approval: what a session's approval goes on from. ok is false where no approval
// ever started one.
func countLeft(s State, w WorkItem) (n int, ok bool) {
	switch {
	case onParentsCount(w):
		p, found := s.Item(w.SplitFrom)
		if !found {
			return 0, true
		}
		return countLeft(s, p)
	case !counted(w) && w.SpentApprovalAt != nil:
		// From before the limit: a spent one has used both its runs.
		return 0, true
	case w.RunsKept != nil && w.RunsLeft != nil && *w.RunsLeft > 0:
		return min(*w.RunsKept, *w.RunsLeft), true
	case w.RunsKept != nil:
		return *w.RunsKept, true
	case w.RunsLeft != nil:
		return *w.RunsLeft, true
	case w.Approved != nil:
		return runsLeft(s, w), true
	}
	return 0, false
}

// keeps is countLeft as the node stores it, nil where it has no room. What a
// piece leaves behind is no count of its own, so it is none.
func (s State) keeps(w WorkItem) *int {
	n, ok := countLeft(s, w)
	if s.SchemaVersion < 10 || !ok {
		return nil
	}
	if onParentsCount(w) {
		n = 0
	}
	return &n
}

// archivedLine is what the node keeps of w once it is archived.
func (s State) archivedLine(w WorkItem, outcome string, at time.Time) Archived {
	a := Archived{ID: w.ID, Outcome: outcome, At: at, RunsKept: s.keeps(w)}
	if a.RunsKept != nil && w.Attempts > 0 {
		a.PlanTask = w.PlanTask
	}
	return a
}

// needsOwner is why only a person may approve w, or nil. A first approval beside
// a twin that used runs would be a second count for one task.
func needsOwner(s State, w WorkItem) *RunsSpentError {
	n, ok := countLeft(s, w)
	if ok {
		if n == 0 {
			return &RunsSpentError{ID: w.ID}
		}
		return nil
	}
	for _, o := range s.WorkItems {
		if _, ran := countLeft(s, o); ran && o.ID != w.ID && o.Attempts > 0 && samePlanTask(o.PlanTask, w.PlanTask) {
			return &RunsSpentError{ID: w.ID, Twin: o.ID}
		}
	}
	for _, o := range s.Archived {
		if samePlanTask(o.PlanTask, w.PlanTask) {
			return &RunsSpentError{ID: w.ID, Twin: o.ID}
		}
	}
	return nil
}

// RunsGoOn reports whether a session's approval of w goes on with a count that
// was started before.
func (s State) RunsGoOn(w WorkItem) bool {
	_, ok := countLeft(s, w)
	return s.SchemaVersion >= 10 && ok
}

// RunsLeft is how many runs w's approval still covers.
func (s State) RunsLeft(w WorkItem) int { return runsLeft(s, w) }

// NeedsOwner reports whether w could be approved now, and only by a person.
func (s State) NeedsOwner(w WorkItem) bool {
	return needsOwner(s, w) != nil && !w.Phase.Done() && Approvable(s, w) == nil && (!s.split(w) || s.NeedsPerson(w))
}

// runsUsed is the runs recorded under w's approval, on every item that shares it.
func runsUsed(s State, w WorkItem) int {
	at, _ := ladderCoveredAt(w)
	root := w.ID
	if p, ok := s.Item(w.SplitFrom); ok {
		if from, _ := ladderCoveredAt(p); from.Equal(at) {
			root = p.ID
		}
	}
	n := 0
	for _, it := range s.Intents {
		id := IntentItem(it.ID)
		p, _ := s.Item(id)
		if (id == root || p.SplitFrom == root) && it.ApprovalAt.Equal(at) && it.Kind != IntentLand {
			n++
		}
	}
	return n
}

func noRunsLeft(s State, w WorkItem) error {
	return fmt.Errorf("%w: the approval covers no more runs of %q: %d are committed", ErrActorNotAllowed, safetext.OneLine(w.ID), runsUsed(s, w))
}

// InheritOp puts a new piece of a split under its parent's approval.
type InheritOp struct {
	ID   string `json:"id"`
	From string `json:"from"`
}

// applyInherit is the one way an approval reaches an item nobody approved, so
// only the daemon's split may send it, and only for a new item that does no more
// than its parent may: same repository, recipe and rigor, nothing else read or
// published. The parent's own approval is spent, since its pieces do the work.
func applyInherit(s *State, op InheritOp, a Actor) error {
	if a.Class != Daemon {
		return fmt.Errorf("%w: a %s may not pass an approval on", ErrActorNotAllowed, a.Class)
	}
	i, ok := s.indexOf(op.ID)
	j, found := s.indexOf(op.From)
	if !ok || !found {
		return fmt.Errorf("%w: no work item %q or %q", ErrNotFound, safetext.OneLine(op.ID), safetext.OneLine(op.From))
	}
	w, p := &s.WorkItems[i], &s.WorkItems[j]
	at, approved := ladderCoveredAt(*p)
	covered, known := ladderCoveredDigest(*s, *p, at)
	if s.split(*p) {
		// The piece before this one spent an approval that may have no run to read
		// the digest from, and an edit since would have ended the split.
		covered, known = SpecDigest(*p), true
	}
	within := func(a, b []string) bool {
		return !slices.ContainsFunc(a, func(e string) bool { return !slices.Contains(b, e) })
	}
	switch {
	case p.SplitFrom != "":
		return fmt.Errorf("%w: %q is a piece, and a piece is never split", ErrInvalid, safetext.OneLine(p.ID))
	case p.LastMove == nil || p.LastMove.Move != string(runstore.MoveSplit) || p.LastMove.At.Before(at):
		return fmt.Errorf("%w: %q was not split", ErrInvalid, safetext.OneLine(p.ID))
	case !approved || !known || covered != SpecDigest(*p) || p.RunsLeft == nil || *p.RunsLeft == 0 || p.Phase.Done():
		return fmt.Errorf("%w: %q has no approval with a run left to pass on", ErrActorNotAllowed, safetext.OneLine(p.ID))
	case w.Phase != PhaseQueued || w.Attempts > 0 || w.Approved != nil || w.SpentApprovalAt != nil || w.SplitFrom != "":
		return fmt.Errorf("%w: %q is not a new item, and only a new one is a piece", ErrInvalid, safetext.OneLine(w.ID))
	case w.Repo != p.Repo || w.Recipe != p.Recipe || w.RigorTier != p.RigorTier ||
		!within(w.Context, p.Context) || !within(w.Publish, p.Publish) || !within(w.PublicationsFrom, p.PublicationsFrom):
		return fmt.Errorf("%w: %q asks for more than the approval of %q covers", ErrActorNotAllowed, safetext.OneLine(w.ID), safetext.OneLine(p.ID))
	}
	w.SplitFrom = p.ID
	w.Approved = &Approval{By: p.ApprovedBy(), At: at, SpecDigest: SpecDigest(*w), Attempts: ApprovalAttempts}
	p.spendApproval()
	return nil
}

// limitReached reports whether w waits for a run its approval has none left for.
func limitReached(s State, w WorkItem, now time.Time) bool {
	at, ok := ladderCoveredAt(w)
	if !ok || runsLeft(s, w) > 0 || s.Holds(w.ID) {
		return false
	}
	// An approval from before the limit counts no bump, and one its retry spent
	// is a failed item as it always was.
	if !counted(w) && (w.Approved == nil || w.Phase == PhaseReview) {
		return false
	}
	if _, open := openIntentOf(s, w.ID); open || stalledAsked(s, w) {
		return false
	}
	if covered, ok := ladderCoveredDigest(s, w, at); ok && covered != SpecDigest(w) {
		return false
	}
	return w.Phase == PhaseQueued || w.Phase == PhaseFailed || bumpDue(s, w, now)
}

// blockSpent hands a person each item at its limit, once: blocked, with the count
// and what to do.
func (c *cycle) blockSpent(ctx context.Context) error {
	for i := range c.nodes {
		c.bind(i)
		for _, w := range slices.Clone(c.state.WorkItems) {
			if !c.fresh || OverCap(c.state) {
				break
			}
			if !limitReached(c.state, w, c.now) || c.tick.Caps.notMine(w) != "" || c.ladderGoing(ladderRun(w)) {
				continue
			}
			if _, err := c.blockAtLimit(ctx, w); err != nil {
				return err
			}
		}
		c.settle()
	}
	c.bind(0)
	return nil
}

// blockAtLimit hands the bound node's item to a person, and answers the note it
// then carries. An item the daemon has blocked already is with a person, for a
// reason this one would hide.
func (c *cycle) blockAtLimit(ctx context.Context, w WorkItem) (string, error) {
	note := fmt.Sprintf("its approval has no runs left (%d used): approve it again to give it more", runsUsed(c.state, w))
	if w.Phase == PhaseBlocked && strings.HasPrefix(w.Note, blockNoteMark) {
		return note, nil
	}
	return note, c.handToPerson(ctx, w, note, NotifyRunsSpent)
}

// handToPerson blocks the bound node's item with note and takes its approval off,
// so that nothing starts for it until a person approves it again.
func (c *cycle) handToPerson(ctx context.Context, w WorkItem, note string, kind Kind) error {
	off, queued, blocked := true, PhaseQueued, PhaseBlocked
	op := WorkItemOp{ID: w.ID, Phase: &blocked, Note: &note, ClearApproval: &off}
	var ops []Op
	switch w.Phase {
	case PhaseFailed:
		// The phase table reaches blocked from failed only through queued.
		ops = append(ops, Op{Op: OpWorkItemUpsert, WorkItem: &WorkItemOp{ID: w.ID, Phase: &queued}})
	case PhaseReview:
		if w.Bump == nil {
			// It marks the open pull request, so a new approval bumps it (reopenBump).
			op.Bump = &BumpState{}
		}
	}
	ops = append(ops, Op{Op: OpWorkItemUpsert, WorkItem: &op})
	next, ok, err := c.applyOrCompact(ctx, c.state, Patch{BaseRev: c.state.Rev, Ops: ops}, Actor{Class: Daemon, Now: c.now})
	if err != nil || !ok {
		return err
	}
	if err := c.commit(ctx, next); err != nil {
		return err
	}
	c.rep.Blocked++
	c.say(ctx, Notification{Kind: kind, Subject: w.ID, Text: note})
	return nil
}

// SpentMayRun reports whether a failed item whose approval is spent may still get
// a run under it: the approval covers the work as it is, and has runs left.
func SpentMayRun(s State, w WorkItem) bool {
	if w.Phase != PhaseFailed || w.RunID == "" || s.Holds(w.ID) || w.Bump != nil && !w.Bump.Bumped {
		return false
	}
	at, approved := ladderCoveredAt(w)
	covered, known := ladderCoveredDigest(s, w, at)
	return approved && known && covered == SpecDigest(w) && counted(w) && runsLeft(s, w) > 0
}
