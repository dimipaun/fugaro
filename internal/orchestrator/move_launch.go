// What launches a move that was picked (D4972, D4977). Moves says what may
// happen; this file holds one pick to it as the item now stands, and starts one
// run. Landing, splitting and asking a person are other files'.

package orchestrator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// Move is one move picked for an item, by the judge or by code.
type Move struct {
	Name   runstore.MoveName
	Engine runstore.EngineStep
	// At is when it was picked, and HeadSHA the head of the pull request it was
	// picked for, "" for an item that has none. It is good for one run.
	At      time.Time
	HeadSHA string
	// Findings is what a rework or a restart is told about the run before it.
	Findings MoveFindings
}

// MoveFindings is what a launch adds to the item's own brief. Its text is a model's,
// which read the pull request: a launcher quotes it, and takes nothing else from
// it.
type MoveFindings struct {
	BlockingIssues []string
	LastFailure    string
	// Run and Digest name a stored task whose findings are taken over as they
	// stand, in place of the two above.
	Run    string
	Digest Digest
}

// MoveFacts is the item's situation as its runs and its host have it at the
// launch. What the state knows (RunsLeft, SplitFrom, Footprint) is read there.
type MoveFacts struct {
	Situation
	// PR is the pull request of the item's last run, 0 where it has none.
	PR      int
	PROpen  bool
	HeadSHA string
}

// moveNoRuns is PlanMove's answer at the task's limit.
const moveNoRuns = "its approval has no runs left"

// moveNoRoom is launchMove's answer while a cap is reached.
const moveNoRoom = "the project runs as many as it may"

// pickStands is why m may not act on w any more, as far as the state alone says,
// and the approval it acts under.
func pickStands(s State, w WorkItem, m Move) (at time.Time, covered Digest, why string) {
	at, approved := ladderCoveredAt(w)
	covered, known := ladderCoveredDigest(s, w, at)
	open, going := openIntentOf(s, w.ID)
	switch {
	case s.SchemaVersion < 10:
		return at, covered, "its node waits for fugaro update"
	case s.Holds(w.ID):
		return at, covered, "a person put it on hold"
	case going && open.Kind == IntentLand, landingOf(s, w).Step == LandStepMerge:
		return at, covered, "it is landing"
	case going:
		return at, covered, "a run of it is going"
	case s.split(w):
		return at, covered, "its pieces do its work"
	case w.Phase != PhaseFailed && w.Phase != PhaseBlocked && w.Phase != PhaseReview:
		return at, covered, "it is " + string(w.Phase)
	case !approved || !known:
		return at, covered, "it has no approval"
	case covered != SpecDigest(w):
		return at, covered, "it was edited since its approval"
	case m.At.IsZero() || !at.Before(m.At):
		return at, covered, "it was approved after the move was picked"
	case slices.ContainsFunc(s.Intents, func(it Intent) bool {
		return IntentItem(it.ID) == w.ID && !it.Judges() && it.Kind != IntentLand && !it.At.Before(stamp(m.At))
	}):
		return at, covered, "a run was started since the move was picked"
	}
	return at, covered, ""
}

// moveStands is pickStands, held to what the host says and to the moves that are
// still offered. It fills in what f leaves to the state.
func moveStands(s State, other crossPhases, w WorkItem, m Move, f *MoveFacts) (at time.Time, covered Digest, why string) {
	at, covered, why = pickStands(s, w, m)
	no := func(why string) (time.Time, Digest, string) { return at, covered, why }
	switch {
	case why != "":
		return no(why)
	case f.PR == 0 && m.HeadSHA != "", f.PR > 0 && !gitprov.SameCommit(m.HeadSHA, f.HeadSHA):
		return no("its pull request is at another head than the move was picked for")
	case f.PR > 0 && !f.PROpen:
		return no("its pull request is not open")
	case !dependenciesMet(s, other, w):
		return no("it waits for other work")
	}
	left := runsLeft(s, w)
	if left == 0 {
		return no(moveNoRuns)
	}
	f.RunsLeft, f.SplitFrom, f.Footprint = &left, w.SplitFrom, w.Footprint
	offers, _ := Moves(f.Situation)
	if !slices.ContainsFunc(offers, func(o runstore.MoveOffer) bool {
		return o.Move == m.Name && (len(o.Engines) == 0 && m.Engine == "" || slices.Contains(o.Engines, m.Engine))
	}) {
		return no(fmt.Sprintf("the move %s is not offered any more", clip(cmp.Or(string(m.Name), "none"))))
	}
	return at, covered, ""
}

// PlanMove is the one launch m comes to, or why it starts nothing. It reads the
// item and not the caps, which are the cycle's.
func PlanMove(s State, other crossPhases, w WorkItem, m Move, f MoveFacts) (a Action, why string) {
	no := func(why string) (Action, string) { return Action{}, why }
	at, covered, why := moveStands(s, other, w, m, &f)
	if why != "" {
		return no(why)
	}
	last := landRun(s, w.ID)
	spec := SpecOf(w)
	spec.Kind, spec.PR, spec.Engine, spec.Findings = IntentFollowUp, f.PR, f.Engine, m.Findings
	if m.Engine == runstore.EngineHigher {
		spec.Engine, _ = escalation.PickEngine(f.Strengths, f.Engine, escalation.Next)
	}
	move := m.Name
	if move == runstore.MoveRetry {
		switch {
		case last.ID == "" || last.isBump():
			return no("its last run is not one to run again")
		case last.Kind == IntentRebase:
			move = runstore.MoveRebase
		case f.PR == 0:
			if last.PR > 0 {
				return no("its pull request could not be read")
			}
			move = runstore.MoveRestart
		}
		spec.Findings = MoveFindings{Run: last.RunID, Digest: last.TaskDigest}
	}
	switch move {
	case runstore.MoveRework, runstore.MoveRetry:
	case runstore.MoveRestart:
		spec.Kind, spec.PR = IntentRun, 0
	case runstore.MoveRebase:
		// A rebase runs on the project's own engine, whatever the work runs on.
		spec.Kind, spec.Recipe, spec.Engine, spec.Findings = IntentRebase, RecipeRebase, "", MoveFindings{}
	default:
		return no(fmt.Sprintf("the move %s starts no run", clip(string(m.Name))))
	}
	if spec.Kind != IntentRun && spec.PR == 0 {
		return no("it has no pull request")
	}
	attempt := attemptsCommitted(s, w.ID) + 1
	note := ""
	if m.Name == runstore.MoveRestart && f.PR > 0 {
		// Nothing here may close a pull request, and a person may still want it.
		note = fmt.Sprintf("it started over: close its old pull request %d unless you need it", f.PR)
	}
	return Action{
		Note: note,
		Kind: ActionMove, ItemID: w.ID, IntentID: IntentID(w.ID, attempt), Attempt: attempt,
		Spec: spec, Digest: covered, ApprovalAt: at,
		Move: &LastMove{Move: string(m.Name), HeadSHA: m.HeadSHA},
	}, ""
}

// moveHeld is why this cycle carries no move out for w.
func (c *cycle) moveHeld(w WorkItem) string {
	if why := c.landHeld(w); why != "" {
		return why
	}
	if c.tick.Caps.notMine(w) != "" {
		return "it is a teammate's"
	}
	// A run the old ladder took has no intent for PlanMove to find.
	if _, going := c.tick.ladderGoing[claimKey(c.state.AgentID, w)]; going || c.ladderUnread(w) {
		return "a run of it is going"
	}
	if c.unreadable[w.Repo] {
		return "its repository could not be read"
	}
	return ""
}

// launchMove starts the one run of a move picked for the bound node's item, or
// says why it starts none. facts is read here, so the move is held to the item as
// it is now. An error is the cycle's: the node is no longer its to write.
func (c *cycle) launchMove(ctx context.Context, w WorkItem, m Move, facts func(context.Context, WorkItem) (MoveFacts, error)) (started bool, why string, err error) {
	if why := c.moveHeld(w); why != "" {
		return false, why, nil
	}
	f, err := facts(ctx, w)
	if err != nil {
		c.note(w.ID, err)
		return false, brief(err.Error()), nil
	}
	a, why := PlanMove(c.state, c.cross, w, m, f)
	switch why {
	case "":
	case moveNoRuns:
		why, err := c.blockAtLimit(ctx, w)
		return false, why, err
	default:
		return false, why, nil
	}
	if !c.counts.Room(c.tick.Caps, c.planned) {
		return false, moveNoRoom, nil
	}
	ticket, ok := c.tick.Breakers.Admit(c.tick.Breakers.launchDeps(w.Repo)...)
	if !ok {
		c.rep.Held++
		c.note(w.ID, ErrHeld)
		return false, brief(ErrHeld.Error()), nil
	}
	starter := Starter{Launcher: c.tick.Launcher, FollowUp: c.tick.FollowUp, Commit: c.commit, Mint: c.tick.Mint, Claims: c.tick.Claims, Upstream: c.tick.Upstream, ClearSince: c.tick.ClearSince}
	next, err := starter.Start(ctx, c.state, a, c.now)
	if errors.Is(err, ErrTooLarge) {
		_, moved, cerr := c.compactNode(ctx, c.at)
		if cerr != nil {
			ticket.Release()
			return false, "", cerr
		}
		if moved {
			next, err = starter.Start(ctx, c.state, a, c.now)
		}
		if errors.Is(err, ErrTooLarge) {
			ticket.Release()
			c.note(w.ID, err)
			c.overflow()
			return false, brief(err.Error()), nil
		}
	}
	if errors.As(err, new(*itemWritten)) {
		back, etag, rerr := c.nodes[c.at].store.Load(ctx)
		if rerr != nil {
			ticket.Release()
			c.fresh = false
			return false, "", rerr
		}
		next, c.etag = back, etag
	}
	c.state = next
	_, started = openIntentOf(next, w.ID)
	if err == nil && !started {
		// Refused for good after the commit: the item is blocked with the reason.
		ticket.Release()
		now, _ := next.Item(w.ID)
		return false, now.Note, nil
	}
	ticket.Done(err)
	if started {
		// Its intent holds the slot, whether or not the start was answered: the next
		// cycles start the same run again.
		c.planned++
	}
	if err == nil {
		c.rep.Carried++
		c.note(w.ID, errStarted)
		if a.Note != "" {
			c.say(ctx, Notification{Kind: NotifyDecisionNeeded, Subject: w.ID, Text: w.ID + ": " + a.Note})
		}
		return true, "", nil
	}
	c.note(w.ID, err)
	var item *ItemRefused
	switch {
	case !c.fresh || ctx.Err() != nil || errors.Is(err, ErrLeaseLost) || errors.Is(err, ErrStateMoved) || errors.Is(err, ErrNoServerTime) || classify(err).Dependency == DepDatabase:
		return started, "", err
	case errors.Is(err, ErrItemClaimed):
		return false, brief(err.Error()), c.skipClaimed(ctx, w.ID, err)
	case errors.Is(err, ErrFollowUpRefused), errors.As(err, &item):
		// Nothing was committed, and the same move would be refused every cycle.
		why := reviewCause(err)
		return false, why, c.handToPerson(ctx, w, why, NotifyDecisionNeeded)
	case errors.Is(err, ErrContextPin):
		c.rep.PinErr = errors.Join(c.rep.PinErr, err)
	case c.skipUnreadableRepo(err), c.holdLaunch(err):
	default:
		c.rep.BusyErr = errors.Join(c.rep.BusyErr, fmt.Errorf("%s: %w", w.ID, err))
	}
	return started, brief(err.Error()), nil
}

// rebaseBack is where the end of a rebase puts an item that it took out of
// failed or blocked (Starter.begin): back to failed, unless the rebase did its
// work. In review nothing would look at the item again. nil leaves it where it is.
func rebaseBack(s State, w WorkItem, it Intent, outcome Outcome) *Phase {
	if it.Kind != IntentRebase || w.Phase != PhaseReview || outcome == OutcomeSucceeded {
		return nil
	}
	before := s
	before.Intents = slices.DeleteFunc(slices.Clone(s.Intents), func(o Intent) bool { return IntentAttempt(o.ID) >= IntentAttempt(it.ID) })
	switch landRun(before, w.ID).Outcome {
	case OutcomeFailed, OutcomeRefused, OutcomeCancelled:
		failed := PhaseFailed
		return &failed
	}
	return nil
}
