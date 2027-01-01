// The ladder's executor: what one cycle walks an item up (E10a).
//
// Two rungs are walked here, and they are the two that start a run of another
// recipe: rung 0's rebase and rung 2's one stronger single pass. Rung 1 is the
// floor of the ladder and today's behaviour — the item goes back to its own
// recipe loop — so the executor starts nothing beside the loop and records
// nothing either, which is what walking it is. Rung 3 and rung 4 are E10b's,
// and what this file leaves for them is the LadderBeyond hook.
//
// The decision is E1's and is pure. Everything a decision cannot be is here:
// the facts gathered out of the daemon's own readings, the launch each rung
// asks for, and the records a move leaves — the item's ledger, which is what
// makes a rung spent, and the audit line and the pull-request comment that say
// so.
//
// Nothing here reads a clock, a file or a host of its own. A cycle's stamps are
// the database server's (D1230) and everything else is a seam (LadderSeams),
// which is what lets a test drive a whole ladder without a run store, a
// provider or a log.

package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/rigor"
)

// The recipes the ladder launches beside the item's own (E5): rung 0's rebase
// and rung 2's one stronger single pass. Both are the catalog's names, and a
// rung names a recipe and never a model — the grade travels beside it, in the
// task the launch builds.
const (
	RecipeRebase   = "rebase"
	RecipeEscalate = "escalate"
	// RecipeReview is the catalog's review of a pull request.
	RecipeReview = "review-only"
)

// LadderSeams is what one cycle walks the ladder through (E10a): the table the
// decision reads, the readings the facts are gathered from, the launcher a rung
// starts its run through, the comment a move posts on the pull request, and the
// audit log every move leaves a line in. All four or none — a Tick built with
// none escalates nothing, which is where a daemon with no run store, no
// provider and no log stands, and the direction a seam that was never wired
// fails in.
//
// Beyond is not part of that: it is where rungs 3 and 4 attach (E10b), and a
// ladder with no hook still walks the two rungs it can.
type LadderSeams struct {
	// Enabled re-reads the switch each cycle, so turning it off stops a running
	// daemon; an error starts nothing and is printed. Nil is on.
	Enabled func() (bool, error)
	// Thresholds is the ladder's own table, already merged by the layers that
	// may set one (E3, E2): the executor reads it and never a config of its
	// own.
	Thresholds escalation.Thresholds
	Read       LadderReader
	Launch     LadderLauncher
	Comment    LadderCommenter
	Log        LadderLog
	// Engines is where rung 2 reads the catalog's strengths and the item's own
	// engine from (docs/grade-engines, D4572). Nil refuses every rung 2 and
	// asks a person, the direction a seam that was never wired fails in.
	Engines LadderEngines
	// Beyond is what the move into rung 3 or rung 4 does (E10b: the judge, the
	// merge under D1245's gate, the split). Nil is this release: the move is
	// recorded and the item is left at the rung.
	Beyond LadderBeyond
}

// Set reports whether every seam a rung can be walked through is there.
func (s LadderSeams) Set() bool {
	return s.Read != nil && s.Launch != nil && s.Comment != nil && s.Log != nil
}

// LadderReading is what the ladder is told about one item from outside this
// package: the two facts only the runs' own records carry (how long the item
// has been going and what it has cost), the two only a host carries (the head
// and whether the last review left anything blocking), the churn E9 compared
// across the item's review rounds, the rigor mode its layers resolved to, and
// whether a run the ladder started for it has not reported yet.
//
// Read false is a reading that could not be made, and it is not the zero
// reading of an item with nothing to say: the decision refuses on facts it
// cannot read (G5), so an unread item is a person's and never rung 1's.
type LadderReading struct {
	Read bool
	// PROpen is whether the host has the pull request open, and Stalled
	// whether it waits on nobody's work: an open pull request that is not
	// stalled is left alone (D5440).
	PROpen             bool
	Stalled            bool
	Mode               rigor.Rigor
	Elapsed            time.Duration
	CostUSD            float64
	Churn              escalation.Kind
	HeadSHA            string
	LastReviewBlocking bool
	// Running is the run id of a ladder run of this item that has started and
	// not reported, or "". It is the half of the idempotence a ledger cannot
	// carry, and the ordinary half: a ladder run is not an attempt, so nothing
	// declares an intent for it and the item reads as an idle one for as long as
	// it goes, while the rung it is spending is already the rung the ledger
	// names. A cycle told nothing here would answer over that run — rung 3 with
	// a reason asserting a rung 2 review that has not come back, or rung 0 again
	// for the head the run's own push has just moved. A cycle that died between
	// asking for the run and writing the rung leaves an item that reads idle in
	// the same way, and is read back the same way (G4). A reader that reports
	// this only for the second case will not report a healthy ladder run.
	Running string
	// RunningSince is when that run started.
	RunningSince time.Time
	// NoRoom is the executor's: the project runs as many as it may, so a hook
	// starts nothing.
	NoRoom bool
}

// LadderReader gathers the ladder's input for one item, each reading from where
// it lives. An error is a read that did not happen and ends the item's turn; an item
// whose runs cannot be read at all is a reading with Read false, which the
// executor turns into a person's question rather than a rung.
type LadderReader interface {
	LadderFacts(ctx context.Context, item WorkItem) (LadderReading, error)
}

// LadderEngines answers the catalog's strengths (only the engines that have
// one) and the engine the item's runs resolve to, "" for none. Resolving the
// item's engine is the implementer's job.
type LadderEngines interface {
	LadderEngines(ctx context.Context, item WorkItem) (strengths map[string]int, current string, err error)
}

// LadderRequest is one launch a rung asks for: the item, the run id the cycle
// has already minted for it, the recipe and the engine the run is built from,
// and the head the rung was decided at.
//
// Every request here is a run of another recipe — a rebase, the one stronger
// pass — which is the ledger's and not an attempt under the item's approval.
// The engine, like the grade before it, belongs to the ladder run's own task
// and never to the item's approved spec: a launch that changed the spec would
// be a launch of work nobody approved.
type LadderRequest struct {
	Item    WorkItem
	RunID   string
	Recipe  string
	Rung    escalation.Rung
	Engine  string
	HeadSHA string
}

// LadderLauncher starts one ladder run under the run id the request carries and
// no other. An error ends the item's turn with the item exactly where it was: the
// launcher is asked before the transition is written, so a run that did not
// start spends nothing and the cycle after this one decides the same rung from
// the same facts.
//
// An implementation must launch the item's context and publications (pinned as
// Starter does) or refuse an item that declares any: a run without them builds
// on something nobody approved.
//
// It is not the intent-first launch D1231 states, and cannot be: a ladder run is
// not an attempt, so no intent is declared for it and there is nothing to commit
// ahead of the launch. What covers the one state that ordering would have — a run
// under way with the write that records it not landed — is the reading's Running.
type LadderLauncher interface {
	LaunchLadder(ctx context.Context, req LadderRequest) error
}

// ClaimedLadder is launcher behind claims: a ladder run works its item as an
// attempt does, so another queue that holds the item stops it too.
func ClaimedLadder(claims ClaimGuard, agentID string, launcher LadderLauncher) LadderLauncher {
	return claimedLadder{claims, agentID, launcher}
}

type claimedLadder struct {
	claims   ClaimGuard
	agentID  string
	launcher LadderLauncher
}

func (l claimedLadder) LaunchLadder(ctx context.Context, req LadderRequest) error {
	if err := takeClaim(ctx, l.claims, l.agentID, req.Item); err != nil {
		return err
	}
	return l.launcher.LaunchLadder(ctx, req)
}

// LadderCommenter posts one comment on the pull request of the item: the
// transition the ladder made, ending in the marker E8 reads back. A host that
// will not take it is a channel that failed and not a record (the triage's own
// rule): the executor reports it and the cycle goes on.
type LadderCommenter interface {
	LadderComment(ctx context.Context, item WorkItem, body string) error
}

// LadderLog is O3's audit log as the ladder writes it, under the id the entry
// derives from the item and the rung: a retry of the same move writes the key
// it wrote before rather than a second line, which is the whole of the log's
// idempotence (G4).
type LadderLog interface {
	Append(ctx context.Context, entry Entry) error
	// LoggedRun is the run id a line carries, "" where there is no line.
	LoggedRun(ctx context.Context, id string) (string, error)
}

// LadderBeyond is the extension point rungs 3 and 4 attach through (E10b). The
// executor calls it in place of what it does for a rung whose move this release
// carries out — the transition and the line, with the item left where it is —
// and what a rung needs beyond that (the advisory judge, the merge under
// D1245's gate, the split) is the hook's own business and its own seams.
//
// It is a function and not an interface because both sides of it are this
// package's: E10b adds its files beside this one and hands its own function to
// LadderSeams. A hook that returns an error ends the item's turn in the cycle
// the way an error of the executor's own would.
//
// What it answers besides the error is what it did with the cycle (LadderAct):
// a move it made — a run it started, a landing it made, a landing's owed work it
// replayed, a split — a wait it is keeping, or neither. A hook that read a head
// and found nothing it may do — a pull request that is already merged with
// nothing left to file, a gate that waits for a person, a judge that vetoed —
// made no move, and the cycle that called it did no work either. The distinction
// is the cycle's own: what counts a hook's work is Report.Escalated, and a hook
// whose every return read as a move would make an item the ladder can never
// finish read as progress every cycle (D1228).
type LadderBeyond func(ctx context.Context, item WorkItem, step escalation.Step, reason escalation.Reason, read LadderReading) (LadderAct, error)

// LadderAct is what a hook past rung 2 did with one cycle, as the executor
// counts it: the three answers LadderBeyond has, and the reason its answer
// cannot be a boolean.
//
// The distinction that needs the third one is the wait. A hook that finds the
// reading still moving has neither acted nor asked anybody, and a cycle read as
// one that did nothing misreports
// a daemon that is waiting, and the item's own question
// is what a wait that never ends owes a person (boundRetry, mergeRetryWindow).
// So the wait is an answer of its own, and the cycle that gets it reads as
// in-flight — the reading the loop already gives a cycle whose only news is a
// run still going (outcome, Report.Waited, D1228, D2705).
type LadderAct int

const (
	// LadderIdle is a hook that read the item and moved nothing: a refusal
	// that asked a person, a launch it may not make, an item it has finished
	// with. The cycle it leaves is one that did nothing.
	LadderIdle LadderAct = iota
	// LadderMoved is a hook that moved the item on: a run started, a landing
	// made, a landing's owed work replayed, a split filed. It is what
	// Report.Escalated counts.
	LadderMoved
	// LadderWaiting is a hook that found the reading still moving and retried
	// the wait (MergeOutcome.Retry) — or one that found the item held, where the
	// person's own release is what the daemon waits on. It moves nothing and
	// asks nobody, and it is not a cycle that did nothing: the daemon is
	// waiting, and what bounds a wait on a reading is the hook's own clock
	// It is what Report.Waited counts.
	LadderWaiting
)

// escalate is one cycle's turn at the ladder: every item on the node, walked as
// far as the facts take it.
//
// It is a cycle's own write or nothing at all: a node this cycle no longer
// holds is not a state to file questions from, and the three questions Plan
// asks before it launches anything are asked here too — a ladder run is a run,
// so a cycle that spends nothing while the budget switch holds starts nothing
// while it holds either. The guard is also what keeps a held cycle off the
// ladder's ledger and off the item's outer attempts: a cycle that returns here
// mints no run id, writes no transition and asks no launcher.
func (c *cycle) escalate(ctx context.Context) error {
	if !c.tick.Ladder.Set() || !c.fresh {
		return nil
	}
	if c.movesOn() {
		c.ladderDrain(ctx)
		return nil
	}
	if c.tick.Caps.KillSwitch || OverCap(c.state) || BreakerOpen(c.state, c.now) {
		return nil
	}
	if on := c.tick.Ladder.Enabled; on != nil {
		ok, err := on()
		if err != nil {
			c.rep.LadderErr = errors.Join(c.rep.LadderErr, err)
			return nil
		}
		if !ok {
			c.tick.ladderGoing = nil
			return nil
		}
	}
	// Every item is read before any is walked, so a run going on a later one
	// holds its slot against an earlier one's launch.
	going := map[string]time.Time{}
	var turns []ladderTurn
	for _, w := range c.state.WorkItems {
		turn, ok, err := c.ladderRead(ctx, w.ID, going)
		if err != nil {
			return err
		}
		if ok {
			turns = append(turns, turn)
		}
	}
	c.ladderCount(going)
	blocked := blocksOthers(c.state)
	for _, turn := range turns {
		if err := c.ladderItem(ctx, turn, blocked); err != nil {
			return err
		}
	}
	return nil
}

// ladderDrain looks for runs that the ladder started before the next-move step took
// over, which waits for their end (ladderUnread). It starts nothing.
func (c *cycle) ladderDrain(ctx context.Context) {
	for _, w := range c.state.WorkItems {
		key := claimKey(c.state.AgentID, w)
		if !c.ladderUnread(w) {
			delete(c.tick.ladderGoing, key)
			continue
		}
		read, err := c.tick.Ladder.Read.LadderFacts(ctx, w)
		switch {
		case err != nil:
			c.note(w.ID, err)
		case read.Running != "":
			if c.tick.ladderGoing == nil {
				c.tick.ladderGoing = map[string]time.Time{}
			}
			c.tick.ladderGoing[key] = c.now
			delete(c.tick.ladderUnreadAt, key)
		case read.Read:
			if c.tick.ladderSeen == nil {
				c.tick.ladderSeen = map[string]bool{}
			}
			c.tick.ladderSeen[key] = true
			delete(c.tick.ladderGoing, key)
		}
	}
}

// ladderTurn is one item's reading, and since when its launch has been busy.
type ladderTurn struct {
	id    string
	read  LadderReading
	since time.Time
}

// ladderCount makes going the ladder's runs under way in the cycle's count.
// They have no intent, so nothing else counts them, and the tick keeps them for
// the next cycle's plan. A slot freed here is that plan's to take first, so the
// count never falls within a cycle.
//
// shortcut: a restarted daemon plans its first cycle without them; keep them in
// the state if that is ever seen to matter.
func (c *cycle) ladderCount(going map[string]time.Time) {
	c.counts.Running += max(0, len(going)-len(c.tick.ladderGoing))
	c.tick.ladderGoing = going
}

// ladderRoom reports whether one more run fits under max_running.
func (c *cycle) ladderRoom() bool {
	return c.counts.Running+c.planned+1 <= c.tick.Caps.MaxRunning
}

// ladderStarted counts a run the ladder has just started.
func (c *cycle) ladderStarted(w WorkItem) {
	key := claimKey(c.state.AgentID, w)
	c.tick.ladderGoing[key] = c.now
	delete(c.tick.ladderSeen, key)
	delete(c.tick.ladderUnreadAt, key)
	c.counts.Running++
}

// ladderRead reads one item, and false where the ladder has nothing to walk it
// by. A run going on it is put in going.
func (c *cycle) ladderRead(ctx context.Context, id string, going map[string]time.Time) (ladderTurn, bool, error) {
	var none ladderTurn
	w, ok := c.state.Item(id)
	// Only a failed item that has a run can have a stalled pull request (D5440).
	if !ok || w.Phase != PhaseFailed || w.RunID == "" || c.waiting[claimKey(c.state.AgentID, w)] {
		return none, false, nil
	}
	if _, open := openIntentOf(c.state, w.ID); open {
		// An attempt of the item's has not reported. What the loop does with it
		// is the loop's — its recovery, its retry, its abandonment — and the
		// ladder starts nothing beside it: a rebase under a run that is going
		// moves the head that run is working on.
		return none, false, nil
	}
	if err := heldByTwin(c.state, w); err != nil {
		c.note(w.ID, err)
		return none, false, nil
	}
	if ladderTransitions(w) >= MaxEscalationTransitions {
		// The bound the validator puts on a ledger, which the ladder itself
		// cannot reach (it spends at most six). A ledger this long was written
		// by something else, and a cycle that kept deciding rungs for it would
		// fail on the write every time.
		return none, false, c.askLadder(ctx, w, ladderFullQuestion(w))
	}
	key := claimKey(c.state.AgentID, w)
	asked := ladderReached(w).Rank() < escalation.R3.Rank() && ladderAsked(c.state, w.ID)
	since, counted := c.tick.ladderGoing[key]
	// A run that was going is read on over the question, or its slot would go.
	if asked && !counted {
		return none, false, nil
	}
	// Only turns in a row count toward followUpBusyLimit, so any other turn
	// forgets the clock.
	c.ladderSince = c.tick.ladderBusy[key]
	delete(c.tick.ladderBusy, key)
	read, err := c.tick.Ladder.Read.LadderFacts(ctx, w)
	if err != nil {
		// Unread is not ended, for a day.
		if counted && c.now.Sub(waitedSince(c.tick.ClearSince, since, w.Repo)) < followUpBusyLimit {
			going[key] = since
		}
		return none, false, c.ladderFailed(ctx, w, err)
	}
	if !read.Read {
		return none, false, c.askLadder(ctx, w, ladderUnreadableQuestion(w))
	}
	if read.Running != "" {
		// A ladder run of the item's has started and not reported: the rung it
		// carries is the rung the item is spending, and what it answers with is
		// the next cycle's. The ledger alone cannot say this — no intent is
		// declared for a run that is not an attempt, so an item with one under
		// way reads exactly like an idle one — and the same reading covers the
		// cycle a daemon's crash left with the launch and not the write (G4).
		// It is counted as a wait, or a long run would read as a cycle that did
		// nothing.
		c.rep.Waited++
		going[key] = c.now
		delete(c.tick.ladderSeen, key)
		delete(c.tick.ladderUnreadAt, key)
		if !read.RunningSince.IsZero() && c.now.Sub(waitedSince(c.tick.ClearSince, read.RunningSince, w.Repo)) >= followUpBusyLimit {
			return none, false, c.askLadder(ctx, w, ladderHeldQuestion(w, read.Running))
		}
		return none, false, nil
	}
	if c.tick.ladderSeen == nil {
		c.tick.ladderSeen = map[string]bool{}
	}
	c.tick.ladderSeen[key] = true
	return ladderTurn{id: id, read: read, since: c.ladderSince}, !asked, nil
}

// ladderUnread reports whether the ladder has a run of w going, or one that
// ended and that it has not read yet. With the ladder off nothing ever reads it,
// and a day after the last read that found it going nothing waits for it.
//
// shortcut: the clock is this process's, as ladderWait's is.
func (c *cycle) ladderUnread(w WorkItem) bool {
	if !c.tick.Ladder.Set() || w.Phase != PhaseFailed || w.Escalation == nil || w.Escalation.OuterAttempts == 0 ||
		c.tick.ladderSeen[claimKey(c.state.AgentID, w)] {
		return false
	}
	if on := c.tick.Ladder.Enabled; on != nil {
		if ok, err := on(); !ok && err == nil {
			return false
		}
	}
	key := claimKey(c.state.AgentID, w)
	since, ok := c.tick.ladderUnreadAt[key]
	if !ok {
		if c.tick.ladderUnreadAt == nil {
			c.tick.ladderUnreadAt = map[string]time.Time{}
		}
		since = c.now
		c.tick.ladderUnreadAt[key] = since
	}
	return c.now.Sub(waitedSince(c.tick.ClearSince, since, w.Repo)) < followUpBusyLimit
}

// ladderItem walks one item one step. The item is looked up again rather than
// carried in from the caller, because every move this cycle makes is a write
// and a write replaces the node the item came from.
func (c *cycle) ladderItem(ctx context.Context, turn ladderTurn, blocked map[string]bool) error {
	w, ok := c.state.Item(turn.id)
	if !ok || w.Phase != PhaseFailed || c.tick.Caps.notMine(w) != "" {
		return nil
	}
	read := turn.read
	c.ladderSince = turn.since
	// Rung 3 goes on past a pull request that is no longer open, so a merged one
	// finishes its landing or is closed off.
	if read.PROpen && !read.Stalled || !read.PROpen && ladderReached(w) != escalation.R3 {
		return nil
	}
	step, reason := escalation.Decide(ladderFacts(c.state, w, read, blocked[w.ID]), c.tick.Ladder.Thresholds)
	if step.Refuse {
		return c.askLadder(ctx, w, ladderRefusedQuestion(w))
	}
	if adoptedMergeRefused(w, step.Rung) {
		// The rung the decision named merges the pull request, and the item is
		// one the daemon adopted at start-up and nobody has approved (D2702).
		// Its run is somebody else's launch — a session's, or a person's — and
		// the ladder's own two launch rungs already refuse an item no approval
		// covers (ladderOuter); this is the other half of the same rule: a
		// merge is the one move nobody can take back, and the person who would
		// be shown the findings has never seen the work. The item is left
		// exactly where it is, and stays there until a person approves it —
		// D2721's fact about the plan is what asks for that, and the cycle
		// after their approval walks the same rung again.
		return nil
	}
	if !ladderEnterable(step.Rung, ladderReached(w)) && !c.ladderReentrant(step.Rung, ladderReached(w)) {
		// A rung the item is at or past is a rung it has spent (G4), and the
		// rung it is at is the one a move is written over.
		return nil
	}
	return c.ladderAct(ctx, w, step, reason, read)
}

// adoptedMergeRefused reports whether the rung the decision named is one the
// ladder may not enter for an item the daemon adopted at start-up (D2702). It
// holds until a person approves the item: the approval is the thing they have
// not given, and the one the item carries after they have is what the same
// questions as any other item's are asked of (ladderCoveredAt, D2042).
func adoptedMergeRefused(w WorkItem, rung escalation.Rung) bool {
	if !w.Adopted || !ladderMerges(rung) {
		return false
	}
	_, approved := ladderCoveredAt(w)
	return !approved
}

// ladderMerges reports whether entering a rung merges the item's pull request.
// Rung 3 is the merge with follow-ups and the only one: rung 4 keeps the branch
// and splits the blocker into smaller tasks (D1246), rung 0's rebase is
// reviewed before anything merges (D2043), and rungs 1 and 2 start no run that
// merges at all.
func ladderMerges(rung escalation.Rung) bool { return rung == escalation.R3 }

// ladderReentrant reports whether an item already at the rung the decision named
// may enter it again, which is what the rungs past the ladder's own runs are.
//
// Rung 3 is a sequence rather than a step — a review of the head, a judge's
// reading of it and a landing — and each of those takes a cycle of its own, so
// the item stands at rung 3 for as long as the sequence runs and every cycle of
// it re-enters the rung it is already at. The state refuses a second transition
// to a rung the item is at (patch.go's appendEscalation), which is why such a
// cycle enters the rung rather than moving to it, and why this is the one place
// the rung is entered more than once. The rung is entered again only where there
// is a hook past rung 2 to carry the sequence out (E10b's gate, D1243); without
// one, a daemon that wired the readings and the launcher but no executor is left
// exactly as it was, and the rung stays the single step ladderEnterable makes of
// it.
func (c *cycle) ladderReentrant(rung, at escalation.Rung) bool {
	if c.tick.Ladder.Beyond == nil || rung != at {
		return false
	}
	return rung == escalation.R3 || rung == escalation.R4
}

// ladderEnterable reports whether an item at rung at may enter the rung the
// decision named. The rungs move forward and never back: a move to a rung the
// item is at or past is refused by the state (patch.go's appendEscalation), so a
// cycle that asked for it would fail on the write every tick and start a run
// nobody recorded on the way.
//
// Rung 0 is the one rung that is a step rather than a place: escalation.Decide
// answers it for a head no rebase has seen, which the ledger's transitions hold
// and its rung does not, so it is enterable while the item is still at rung 0 —
// including while it is at no rung at all — and never once the item has moved
// on: the rebase is the cheap step at the bottom of the ladder, and an item at
// rung 1 or past it is one the rungs above it answer for.
func ladderEnterable(rung, at escalation.Rung) bool {
	if rung == escalation.R0 {
		return at.Rank() <= escalation.R0.Rank()
	}
	return rung.Rank() > at.Rank()
}

// ladderAct carries out the one step the decision named, and false where a rung
// starts nothing here.
func (c *cycle) ladderAct(ctx context.Context, w WorkItem, step escalation.Step, reason escalation.Reason, read LadderReading) error {
	switch step.Rung {
	case escalation.R0, escalation.R2:
		req, ok := c.ladderOuter(w, step, read)
		if !ok {
			// A run of another recipe is the item's approval's to cover, and
			// the ladder has no approval of its own (G6, G15). An item no
			// approval covers is left where it is: a rung entered by a run
			// nobody approved is the standing approval D2042 refuses.
			return nil
		}
		if !c.ladderRoom() {
			c.rep.Waited++
			return nil
		}
		if step.Rung == escalation.R2 {
			engine, picked, err := c.ladderPick(ctx, w, step.Pick)
			if err != nil {
				return c.ladderFailed(ctx, w, err)
			}
			if !picked {
				return c.askLadder(ctx, w, ladderPickQuestion(w))
			}
			req.Engine = engine
		}
		head := ""
		if step.Rung == escalation.R0 {
			head = read.HeadSHA
		}
		// The run is asked for before the rung is written, because the
		// transition is evidence and not only a spend: the head it names is one
		// a rebase has moved, which decide.go's rebaseAvailable then refuses for
		// good, and the rung it names is one a review has read, which the cycle
		// after it answers rung 3 from with a reason that says the review came
		// back. A launch that fails — a launcher that refuses, a mint that does
		// — therefore leaves the item exactly where it was, rather than a rung
		// spent on a run that never happened. The other direction is the
		// reading's Running: a run that started with the write recording it not
		// landed.
		// A rung the node cannot take counts toward no bound, so its run would
		// be launched again every cycle: the write is tried first, under an id
		// of a run id's length, and not kept.
		patch := c.ladderPatch(w, step, reason, head, "00000000-000000-0000", true)
		if _, fits, err := c.applyOrCompact(ctx, c.state, patch, Actor{Class: Daemon, Now: c.now}); err != nil || !fits {
			return err
		}
		runID, err := launchLogged(ctx, c.tick.Ladder.Log, c.tick.Ladder.Launch, func() (string, error) { return c.tick.Mint(c.now) }, ladderTransition(w, step), req)
		if err != nil {
			return c.ladderFailed(ctx, w, err)
		}
		c.ladderStarted(w)
		landed, err := c.ladderRecord(ctx, w, step, reason, head, runID, true)
		if err != nil {
			return err
		}
		if !landed {
			return nil
		}
		return c.ladderSay(ctx, w, step, reason, runID, req.Engine)
	case escalation.R1:
		// Rung 1 is the floor of the ladder and today's behaviour: the item
		// goes back to its own recipe loop, which is the loop's work and not a
		// run beside it, so there is nothing to start and nothing to record —
		// escalation.Decide answers the floor with no reason, and a transition
		// is why an item entered a rung.
		//
		// The resume an item past its approval's attempts would take is E11's
		// LadderLaunch, and nothing can carry it out yet: an intent is declared
		// under a standing approval and nothing else (patch.go's commitIntent),
		// and the item a resume starts from is one whose approval a retry has
		// spent. That write side is E7's file, so this release leaves the item
		// to its loop rather than planning a launch nothing can start.
		return nil
	default:
		return c.ladderBeyond(ctx, w, step, reason, read)
	}
}

// ladderLaunchable reports whether the ladder may start a run for this item at
// all, in the state the cycle is holding: the loop's own two questions (the item
// is one an attempt may be declared from, and nothing it depends on is still
// open), the item's own approval (D2042, G15) — the standing one, or the one a
// retry spent — the ladder's count of the runs it has already spent, and the
// item's hold, which is a person's or a session's stop on it.
//
// other is what the cycle resolved the item's cross references to (D3208), as
// the plan reads them: a ladder run is a run, and one started for an item whose
// work in another orchestrator is not done is the launch the plan holds back,
// made by another door. A caller that holds no such reading passes nil, and the
// reference then holds the item — the direction a launch fails in.
//
// Every launch the ladder makes is held to this, whichever rung asks for it:
// the rungs this file walks call it through ladderOuter, and the hook past rung
// 2 calls it before it launches a review or a judge, which are runs of the
// item's own work and are spent under a person's approval exactly as a rebase
// is. Its own rung 3 balance is what the rule reads, so a launch the hook makes
// is counted here and not only in the transition a rung below writes.
func ladderLaunchable(s State, other crossPhases, w WorkItem) bool {
	// An item still waiting on work that is not done gets no run: the rebase
	// would move a head under the item waiting on it.
	return ladderAllowed(s, w) && dependenciesMet(s, other, w)
}

// LadderMayRun reports whether the ladder may yet start a run for w, now or once
// its dependencies are done. It walks failed items that had a run (ladderRead).
func LadderMayRun(s State, w WorkItem) bool {
	return w.Phase == PhaseFailed && w.RunID != "" && ladderAllowed(s, w)
}

// ladderAllowed is ladderLaunchable without the item's dependencies.
func ladderAllowed(s State, w WorkItem) bool {
	if s.Holds(w.ID) {
		// A hold stops every run the daemon would make for the item, and a rung
		// is a run like any other: the pause is the same one the brief prints,
		// and an item a person held is left at its rung until it is cleared.
		return false
	}
	if !startable(w.Phase) {
		// A ladder run is a run: an item a run is moving through is not one to
		// start beside it.
		return false
	}
	if w.Bump != nil && !w.Bump.Bumped {
		// Its bump blocked it with a pull request open (D4955).
		return false
	}
	at, ok := ladderCoveredAt(w)
	if !ok {
		return false
	}
	covered, ok := ladderCoveredDigest(s, w, at)
	if !ok || SpecDigest(w) != covered {
		// The approval covers the spec it was given over, and an item edited
		// since is another spec: what the ladder escalates is the work a person
		// read, or nothing at all.
		return false
	}
	return LadderRuns(s, w) < MaxOuterAttempts && (!counted(w) || runsLeft(s, w) > 0)
}

// ladderOuter is the launch rungs 0 and 2 ask for, and false where the ladder
// may not start one. See ladderLaunchable for the four questions it is held to.
//
// The cost ceiling is not read here. It is the decision's (D2038): the reading
// carries the spend, escalation.Decide answers rung 3 for an item past the
// ceiling whatever rung it is at, and rung 3 starts nothing here — the hook
// past rung 2 is where that stop is carried out. The per-item ceiling a rung 1
// resume is held by is RunView.Spend's (launch.go).
func (c *cycle) ladderOuter(w WorkItem, step escalation.Step, read LadderReading) (LadderRequest, bool) {
	if !ladderLaunchable(c.state, c.cross, w) {
		return LadderRequest{}, false
	}
	recipe := RecipeRebase
	if step.Rung == escalation.R2 {
		recipe = RecipeEscalate
	}
	return LadderRequest{Item: w, Recipe: recipe, Rung: step.Rung, HeadSHA: read.HeadSHA}, true
}

// ladderPick is the engine rung 2 runs on: escalation.PickEngine over the
// catalog's strengths and the item's own engine. false is a pick that found
// none, or no seam to read the catalog from.
func (c *cycle) ladderPick(ctx context.Context, w WorkItem, p escalation.Pick) (string, bool, error) {
	if c.tick.Ladder.Engines == nil {
		return "", false, nil
	}
	strengths, current, err := c.tick.Ladder.Engines.LadderEngines(ctx, w)
	if err != nil {
		return "", false, err
	}
	engine, ok := escalation.PickEngine(strengths, current, p)
	return engine, ok, nil
}

// ladderBeyond hands a rung past the two this file walks — rung 3's judge and
// the merge or the split past it — to the hook they attach through (E10b), and
// records the move itself where no hook is wired: an item that has entered rung
// 3 or rung 4 is left where it is, which is the stop
// D2030 and D2037 state — the ladder never walks back off either, whatever a
// fact recomputed each cycle says.
//
// The hook writes through its own seams and not through this cycle, so what the
// cycle holds once it returns is the node as it was before those writes: it
// re-reads the node here (reread), which is what keeps the rest of the Step's
// writes — another item's question, the triage, the decision — from being
// refused under an ETag the hook's write has already moved past.
//
// A hook that fails asks for the same re-read, and for the same reason: the
// moves it landed before the failure are on the node exactly as a clean return's
// are. The hook's own error is what the cycle reports; a re-read that fails too
// is joined to it.
//
// The move a hook carries out is counted here, which is what Report.Escalated
// means by "a rung recorded for the hook the rungs past rung 2 attach through":
// the review a rung 3 launched, the head it judged and the landing it made are
// the whole of what such a cycle did, and nothing else in the Step counts them.
//
// Only a hook that moved is counted, and the hook is what says so (LadderBeyond
// answers the move with its error): an item the ladder has finished with — the
// pull request at its head is merged — is answered with rung 3 by every later
// decision, so counting each of those returns would report progress for ever.
//
// A rung 3 hook that refuses on a reading which has stopped moving asks its own
// question about the item (mergeQuestionOp). A wait on something still moving
// asks nobody: the hook answers LadderWaiting, Report.Waited counts it, and the
// cycle reads as one waiting on something still going (outcome, D2705). What
// bounds such a wait is the hook's own clock, because a reading can look like
// movement and never move: past the bound the wait is a refusal like any other
// and asks the item's own question (boundRetry, mergeRetryWindow).
func (c *cycle) ladderBeyond(ctx context.Context, w WorkItem, step escalation.Step, reason escalation.Reason, read LadderReading) error {
	if c.tick.Ladder.Beyond == nil {
		runID := w.RunID
		landed, err := c.ladderRecord(ctx, w, step, reason, "", runID, false)
		if err != nil {
			return err
		}
		if !landed {
			return nil
		}
		return c.ladderSay(ctx, w, step, reason, runID, "")
	}
	read.NoRoom = !c.ladderRoom()
	act, err := c.tick.Ladder.Beyond(ctx, w, step, reason, read)
	if err != nil {
		if rerr := c.reread(ctx); rerr != nil {
			return errors.Join(err, rerr)
		}
		if errors.Is(err, ErrTooLarge) && stateBytes(c.state) > CompactTarget {
			// The hook's write did not fit: make room for the next cycle's, or
			// name the node, as a rung below does.
			_, moved, err := c.compactNode(ctx, c.at)
			if err == nil && !moved {
				c.overflow()
			}
			return err
		}
		return c.ladderFailed(ctx, w, err)
	}
	switch act {
	case LadderMoved:
		c.rep.Escalated++
		c.ladderStarted(w)
	case LadderWaiting:
		c.rep.Waited++
	}
	return c.reread(ctx)
}

// ladderFailed ends one item's turn over a failed read, launch or hook. What it
// returns ends the cycle: the daemon no longer holds the node, or has no clock.
func (c *cycle) ladderFailed(ctx context.Context, w WorkItem, err error) error {
	switch {
	case !c.fresh || ctx.Err() != nil || errors.Is(err, ErrLeaseLost) || errors.Is(err, ErrStateMoved) || errors.Is(err, ErrNoServerTime):
		return err
	case errors.Is(err, ErrItemClaimed):
		c.note(w.ID, err)
		return c.skipClaimed(ctx, w.ID, err)
	case errors.Is(err, ErrHeld):
		// The breaker says its own line, and an outage is not the item's wait.
		c.ladderWait(w, c.ladderSince)
	case errors.Is(err, ErrFollowUpBusy):
		if !c.newRunsHeld(err) {
			c.rep.LadderErr = errors.Join(c.rep.LadderErr, fmt.Errorf("%s: %w", w.ID, err))
		}
		since := c.ladderSince
		if since.IsZero() {
			since = c.now
		}
		if c.now.Sub(waitedSince(c.tick.ClearSince, since, w.Repo)) >= followUpBusyLimit {
			return c.askLadder(ctx, w, ladderBusyQuestion(w, err))
		}
		c.ladderWait(w, since)
	case errors.Is(err, ErrFollowUpRefused):
		// askLadder says nothing over a resolved question, so the refusal is
		// printed or the item would retry in silence.
		if d, ok := c.state.Decision(ladderQuestionID(w.ID)); ok && d.Resolved() {
			c.rep.LadderErr = errors.Join(c.rep.LadderErr, fmt.Errorf("%s: %w", w.ID, err))
		}
		return c.askLadder(ctx, w, ladderLaunchRefusedQuestion(w, err))
	default:
		c.rep.LadderErr = errors.Join(c.rep.LadderErr, fmt.Errorf("%s: %w", w.ID, err))
	}
	return nil
}

// ladderWait counts a wait and keeps the clock of a busy one.
//
// shortcut: the clock is this process's, so a restart starts it again; keep it
// in the sweep's store if daemons restart more often than daily.
func (c *cycle) ladderWait(w WorkItem, since time.Time) {
	c.rep.Waited++
	if since.IsZero() {
		return
	}
	if c.tick.ladderBusy == nil {
		c.tick.ladderBusy = map[string]time.Time{}
	}
	c.tick.ladderBusy[claimKey(c.state.AgentID, w)] = since
}

// launchLogged asks for one ladder run, under the id the line at transition
// carries. The line is written before the launcher is asked: a start that landed
// and answered an error, or whose ledger write was lost, is asked again under the
// same id, which the launcher answers without a second run.
func launchLogged(ctx context.Context, log LadderLog, launcher LadderLauncher, mint func() (string, error), transition string, req LadderRequest) (string, error) {
	runID, err := log.LoggedRun(ctx, EntryID(req.Item.ID, transition))
	if err != nil {
		return "", err
	}
	launch := func(fresh bool) error {
		if fresh {
			if runID, err = mint(); err != nil {
				return err
			}
			if err := log.Append(ctx, Entry{Subject: req.Item.ID, Transition: transition, Text: "escalation: run: " + req.Recipe, RunID: runID}); err != nil {
				return err
			}
		}
		req.RunID = runID
		return launcher.LaunchLadder(ctx, req)
	}
	err = launch(runID == "")
	if errors.Is(err, ErrStaleRunID) {
		err = launch(true)
	}
	if err != nil {
		return "", err
	}
	return runID, nil
}

// ErrStaleRunID is a launch refused because its run id holds another task, for a
// run that never started: a new id is the way on.
var ErrStaleRunID = errors.New("the run id holds another task")

// ladderRecord moves the item's ledger to the rung, appending the transition
// that says why. It is a daemon write of a daemon-only field (G12) and the
// whole of what the ladder changes on the node: the rung, the count of the
// runs it has spent and the transition, and never a phase, an approval or an
// intent.
//
// runID is the run this move is about — the ladder's own where it launched one,
// and the item's where the rung starts nothing — and it lands in the block
// beside the item's repository. The two are what a reader that may read this
// block and nothing above it needs (E12, F27): the repository says whose report
// the ledger belongs in, and the run joins to the record that carries the
// chain's pull request, hours and cost.
//
// The write is a write like the fold's: a node whose size fence refuses it is
// compacted and the move applied once more (applyOrCompact), and a node that
// still will not take it is named (Overflow) and the move is left for the next
// cycle. It reports whether the move landed, because the line and the comment
// that follow it (ladderSay) are about a rung now on the node and must not be
// said for one that is not — and one write that cannot land must not end the
// cycle (requirement 3).
func (c *cycle) ladderRecord(ctx context.Context, w WorkItem, step escalation.Step, reason escalation.Reason, head, runID string, launched bool) (bool, error) {
	st, ok, err := c.applyOrCompact(ctx, c.state, c.ladderPatch(w, step, reason, head, runID, launched), Actor{Class: Daemon, Now: c.now})
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	if err := c.commit(ctx, st); err != nil {
		return false, err
	}
	return true, nil
}

// ladderPatch is the write ladderRecord makes.
func (c *cycle) ladderPatch(w WorkItem, step escalation.Step, reason escalation.Reason, head, runID string, launched bool) Patch {
	held := Escalation{}
	if w.Escalation != nil {
		held = *w.Escalation
	}
	next := Escalation{
		Repo:          w.Repo,
		RunID:         runID,
		Rung:          step.Rung,
		EnteredAt:     c.now,
		OuterAttempts: held.OuterAttempts,
		Transitions: append(append([]Transition{}, held.Transitions...),
			Transition{From: held.Rung, To: step.Rung, Reason: reason, At: c.now, HeadSHA: head}),
	}
	if launched {
		next.OuterAttempts++
	}
	op := Op{Op: OpWorkItemUpsert, WorkItem: &WorkItemOp{ID: w.ID, Escalation: &next}}
	return Patch{BaseRev: c.state.Rev, Ops: []Op{op}}
}

// ladderSay writes the line the log keeps and posts the comment the pull
// request reads, once the move has landed. A comment a host will not take is
// reported on the cycle and never fails it: the comment is a channel and the
// ledger is the record.
func (c *cycle) ladderSay(ctx context.Context, w WorkItem, step escalation.Step, reason escalation.Reason, runID, engine string) error {
	move := ladderMove(step, reason, runID)
	if engine != "" {
		move += " at engine " + engine
	}
	entry := Entry{Subject: w.ID, Transition: ladderTransition(w, step), Text: "escalation: " + move}
	if step.Rung == escalation.R0 || step.Rung == escalation.R2 {
		// The line that says which run is the ladder's own.
		entry.RunID = runID
	}
	if err := c.tick.Ladder.Log.Append(ctx, entry); err != nil {
		return err
	}
	if err := c.tick.Ladder.Comment.LadderComment(ctx, w, ladderComment(step, move, runID)); err != nil {
		c.rep.LadderErr = errors.Join(c.rep.LadderErr, err)
	}
	c.rep.Escalated++
	return nil
}

// askLadder raises the one question a ladder that cannot decide something owes
// a person, under the name ladderQuestionID derives from the item, and says so
// once: a decision whose id the node already carries is the question already
// asked, and a cycle that re-runs after its write landed asks nothing more.
func (c *cycle) askLadder(ctx context.Context, w WorkItem, question string) error {
	id := ladderQuestionID(w.ID)
	if _, ok := c.state.Decision(id); ok {
		return nil
	}
	op := Op{Op: OpDecisionAdd, Decision: &DecisionOp{ID: id, Question: question, WaitingOn: OnPerson}}
	// A question is a write like the fold's: a node whose size fence refuses it
	// is compacted and the question applied once more (applyOrCompact), and a
	// node that still will not take it is left without the question rather than
	// ending the cycle — the next cycle asks it (requirement 3).
	next, ok, err := c.applyOrCompact(ctx, c.state, Patch{BaseRev: c.state.Rev, Ops: []Op{op}}, Actor{Class: Daemon, Now: c.now})
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if err := c.commit(ctx, next); err != nil {
		return err
	}
	c.say(ctx, Notification{Kind: NotifyDecisionNeeded, Subject: id, Text: question})
	return nil
}

// ladderQuestionID is the name the ladder's question about one item is written
// under. It is the item's own id with the ladder's suffix while the two fit the
// 64 characters a name may be — a work item id may be 64 itself (idRE,
// validate.go) — and otherwise the item's id cut to fit with a digest of the
// whole of it behind, which is what keeps a name the state accepts and keeps
// two long ids that share a prefix apart.
//
// The cut is the shorter of the id and the room the tail leaves, because the
// two are not ordered: an id of 54 characters is one the suffix alone does not
// fit and that is still shorter than the 55 the tail leaves, so an id taken as
// a cut of that length would be read past its end.
func ladderQuestionID(itemID string) string {
	const suffix = "-escalation"
	if len(itemID)+len(suffix) <= maxNameRunes {
		return itemID + suffix
	}
	sum := sha256.Sum256([]byte(itemID))
	tail := "-" + hex.EncodeToString(sum[:])[:questionHashHex]
	return itemID[:min(len(itemID), maxNameRunes-len(tail))] + tail
}

const (
	// maxNameRunes is the longest name idRE accepts (validate.go). A derived
	// name over it is refused by the state, and a question the node will not
	// take is a cycle that fails on every tick.
	maxNameRunes = 64
	// questionHashHex is how much of the digest of a long item id is kept: the
	// cut-down id carries the item, and the digest carries what the cut dropped.
	questionHashHex = 8
)

// ladderFacts is the decision's input, built from the reading and the node. The
// two counts D2042 keeps apart are the whole of it: the attempts are the item's
// own recipe's runs, which the intents hold, and the runs the ladder launched
// are its ledger's, which is why neither is read off the other.
func ladderFacts(s State, w WorkItem, read LadderReading, blocks bool) escalation.Facts {
	reached, heads, r2 := ladderLedger(w)
	return escalation.Facts{
		Mode:               read.Mode,
		Elapsed:            read.Elapsed,
		Attempts:           ladderAttempts(s, w),
		CostUSD:            read.CostUSD,
		BlocksOthers:       blocks,
		Churn:              read.Churn,
		HeadSHA:            read.HeadSHA,
		LastReviewBlocking: read.LastReviewBlocking,
		Reached:            reached,
		RebasedHeads:       heads,
		R2Runs:             r2,
	}
}

// ladderAttempts is how many normal runs of the item's own spec its intents
// hold. A run of another recipe — a rebase, the one stronger pass — is not an
// attempt and is recorded in the ledger instead (E11), so what is here is the
// item's own recipe and nothing else.
func ladderAttempts(s State, w WorkItem) int {
	digest := SpecDigest(w)
	n := 0
	for _, it := range s.Intents {
		if IntentItem(it.ID) == w.ID && it.SpecDigest == digest && it.ownRun() {
			n++
		}
	}
	return n
}

// ladderLedger is the ledger as the decision reads it: the rung the item is at,
// every head a rung 0 run has been spent by, and how many rung 2 runs it has
// had.
func ladderLedger(w WorkItem) (escalation.Rung, []string, int) {
	if w.Escalation == nil {
		return "", nil, 0
	}
	var heads []string
	r2 := 0
	for _, tr := range w.Escalation.Transitions {
		if tr.To == escalation.R0 && tr.HeadSHA != "" {
			heads = append(heads, tr.HeadSHA)
		}
		if tr.To == escalation.R2 {
			r2++
		}
	}
	return w.Escalation.Rung, heads, r2
}

// ladderReached is the rung the item is at.
func ladderReached(w WorkItem) escalation.Rung {
	if w.Escalation == nil {
		return ""
	}
	return w.Escalation.Rung
}

// ladderTransitions is how many transitions the item's ledger holds.
func ladderTransitions(w WorkItem) int {
	if w.Escalation == nil {
		return 0
	}
	return len(w.Escalation.Transitions)
}

// blocksOthers is the critical-path flag G7 states, for every item on the node
// in one pass: an item is on the critical path when another item a person's
// approval stands for, and that has not reached a terminal phase, names it in
// DependsOn.
//
// It is a scan of the node and never a walk of the graph, because DependsOn is
// a graph a session writes and a cycle in it is a graph somebody wrote: a walk
// would be a loop with nothing to stop it, and the answer is the same whether
// the graph is a tree or a cycle. An item no approval stands for names nothing
// either — the flag halves times and raises grades, and a person must have
// approved the work that waits (F15).
func blocksOthers(s State) map[string]bool {
	out := map[string]bool{}
	for _, w := range s.WorkItems {
		if w.Phase.Done() || (w.Approved == nil && w.SpentApprovalAt == nil) {
			continue
		}
		for _, dep := range w.DependsOn {
			out[dep] = true
		}
	}
	return out
}

// ladderMove is one move as one line of closed codes: the rung, the reason the
// decision gave for it and the run that carries it.
// Nothing here is a path, a finding, a prompt or a model (G8), which is what
// lets the same line go into the log and onto the pull request.
func ladderMove(step escalation.Step, reason escalation.Reason, runID string) string {
	line := "rung " + string(step.Rung)
	if reason != "" {
		line += " (" + string(reason) + ")"
	}
	if runID != "" {
		line += ", run " + runID
	}
	return line
}

// ladderComment is what the pull request is told about one move, ending in the
// marker E8 reads back. The marker names the run whose comment this is — the
// one the rung started, or the item's own run where the rung starts none — and
// a comment with no run to name is posted without one, because a marker around
// no run id is one no reader can place.
func ladderComment(step escalation.Step, move, runID string) string {
	body := "**Fugaro:** the ladder moved this pull request to " + move + "."
	if runID == "" {
		return body
	}
	return body + "\n\n" + gitprov.TransitionMarker(runID, string(step.Rung))
}

// ladderTransition is the audit id's transition half for one move: the rung,
// and for rung 0 the ordinal of the rebase, so the line says which of the two
// rebases an item may spend it is about. A repeated cycle writes the key it
// wrote before rather than a second line, which is the whole of what the log
// promises (G4).
func ladderTransition(w WorkItem, step escalation.Step) string {
	name := "ladder-" + strings.ToLower(string(step.Rung))
	if step.Rung == escalation.R0 {
		_, heads, _ := ladderLedger(w)
		return name + "-" + strconv.Itoa(len(heads)+1)
	}
	return name
}

// LadderRunLines are the ids of every log line that can name a rebase or an
// escalate of the item: what ladderTransition writes for rungs 0 and 2.
func LadderRunLines(itemID string) []string {
	lines := []string{EntryID(itemID, "ladder-r2")}
	for n := range escalation.MaxRebases {
		lines = append(lines, EntryID(itemID, "ladder-r0-"+strconv.Itoa(n+1)))
	}
	return lines
}

// ladderUnreadableQuestion is what a person is asked about an item whose runs
// the daemon cannot read: every fact the ladder decides on comes from those
// records, and a rung decided on a reading that was not made is the guess G5
// refuses.
func ladderUnreadableQuestion(w WorkItem) string {
	return "The escalation ladder cannot read the runs behind " + w.ID + ": its age, its cost, its head and its review churn come from records that could not be read, so no rung is decided for it. Read the item and decide what happens to it."
}

// ladderRefusedQuestion is what a person is asked about an item the ladder will
// not decide a rung for: the thresholds that decide it are not readable, and
// nothing here has a default — a mode with no row and a threshold nobody set
// are each a clock nobody chose.
func ladderRefusedQuestion(w WorkItem) string {
	return "The escalation ladder will not decide a rung for " + w.ID + ": the thresholds that decide it are not readable. Set them, or decide the item yourself."
}

// ladderLaunchRefusedQuestion is what a person is asked about a launch that was
// refused; the state clips it, so the reason comes last.
func ladderLaunchRefusedQuestion(w WorkItem, err error) string {
	return "The escalation ladder's run for " + w.ID + " was refused. Fix it, or decide the item yourself: " + err.Error()
}

// ladderBusyQuestion is what a person is asked about a launch that has waited
// too long; the reason comes last, as above.
func ladderBusyQuestion(w WorkItem, err error) string {
	return "The escalation ladder could not start a run for " + w.ID + " for 24h. Fix it, or decide the item yourself: " + err.Error()
}

// ladderHeldQuestion is what a person is asked about a run that has held the
// pull request too long.
func ladderHeldQuestion(w WorkItem, runID string) string {
	return "Run " + runID + " has held the pull request of " + w.ID + " for 24h, so the escalation ladder waits. Cancel it, or decide the item yourself."
}

// ladderPickQuestion is what a person is asked when rung 2 finds no engine
// stronger than the item's own (D4573): the fix is a strength above it.
func ladderPickQuestion(w WorkItem) string {
	return "Rung 2 found no stronger engine for " + w.ID + ": give one a higher strength (fugaro engines set NAME --strength N), or decide the item yourself."
}

// ladderFullQuestion is what a person is asked about an item whose ledger holds
// more transitions than a ledger may: the ladder spends at most six, so this
// one was written by something else, and every further rung would be a write
// the state refuses.
func ladderFullQuestion(w WorkItem) string {
	return "The escalation ledger of " + w.ID + " is full: it carries more transitions than the state accepts, so no rung can be recorded for it. Read the item and decide what happens to it."
}
