// The sweep: each cycle, in every node, an item past its deadline is acted on,
// so nothing waits for ever (docs/orchestrator-reliability/spec.md §6).
//
// Recovery under the same run id goes first (carry). What recovery cannot settle
// goes to a person, as a question on the state node: the one node `orchestrator
// answer` reaches.

package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

const (
	// maxRefusedReissues is how many refused re-issues end an attempt.
	maxRefusedReissues = 3
	// maxSweepQuestions is how many of the sweep's questions stand at once, so
	// they never crowd out the node's others; health lists every overdue item.
	maxSweepQuestions = 20
	// handMadeLimit is how long an item may read running with no attempt open.
	handMadeLimit = 3 * time.Hour
	// heldLaunchLimit is how long a hold only a person may be able to lift stands
	// before it is asked about (LaunchHeld.AskPerson).
	heldLaunchLimit = 24 * time.Hour
	// unreadLimit is how long upstreams may stay unread before a person is asked.
	unreadLimit = 30 * time.Minute
	// overduePrefix is the daemon's own: it closes these questions itself.
	overduePrefix = "overdue-"
)

// The states a waiting item is in.
const (
	WaitReady    = "ready"    // approved, and no attempt committed
	WaitStarting = "starting" // an attempt whose run never started
	WaitRunning  = "running"
	WaitReview   = "review"
	WaitUpstream = "upstream" // approved, and its upstream cannot be looked up
	WaitLanding  = "landing"  // in review, and its landing is under way or with a person
	WaitJudge    = "judge"    // stopped, and the judge of its next move is still to answer, or a person is
)

// Sweep is what the sweep keeps between cycles and across a restart. A daemon
// that dies before the cycle's health write loses that cycle's part of it.
type Sweep struct {
	Waiting []WaitingItem
	Refused []RefusedReissues
}

// SweepStore reads what the last daemon kept.
type SweepStore interface {
	LoadSweep(ctx context.Context) (Sweep, error)
}

// ExecutionFinder says whether the platform is running an execution of a run
// the runs bucket holds no launch of.
type ExecutionFinder interface {
	RunGoing(ctx context.Context, runID string) (bool, error)
}

// LaunchHeld is a launch refused for want of room (a cap or a full project) or
// of a pool. The item is not at fault, so the refusal counts against nothing.
type LaunchHeld struct {
	By  string
	Err error
	// CycleGoesOn is false for a refusal every other launch would meet too, which
	// ends the cycle.
	CycleGoesOn bool
	// AskPerson is a hold that may never lift by itself.
	AskPerson bool
	// NewRuns is a hold on new runs, one cause for every launch it stops, so the
	// report says it once and names no item.
	NewRuns bool
}

func (e *LaunchHeld) Error() string { return e.Err.Error() }

func (e *LaunchHeld) Unwrap() error { return e.Err }

// Sweep is what to store, or nil while the stored one was never read.
func (t *Tick) Sweep() *Sweep { return t.sweep }

func (t *Tick) loadSweep(ctx context.Context) {
	if t.SweepStore == nil || t.sweep != nil {
		return
	}
	// A failed read is tried again next cycle; until then nothing is swept, or
	// every clock would restart.
	if s, err := t.SweepStore.LoadSweep(ctx); err == nil {
		t.sweep = &s
	}
}

// refuse counts one refused re-issue of run.
func (s *Sweep) refuse(item, run string) int {
	i := slices.IndexFunc(s.Refused, func(r RefusedReissues) bool { return r.Run == run })
	if i < 0 {
		i = len(s.Refused)
		s.Refused = append(s.Refused, RefusedReissues{Item: item, Run: run})
	}
	s.Refused[i].Count++
	return s.Refused[i].Count
}

// cause is why run was refused: the why kept when it was first told to stop, else
// this one, which is kept if it is told to stop now.
func (s *Sweep) cause(run, why string, stopped bool) string {
	i := slices.IndexFunc(s.Refused, func(r RefusedReissues) bool { return r.Run == run })
	if kept := s.Refused[i].Cause; kept != "" {
		return kept
	}
	if stopped {
		s.Refused[i].Cause = why
	}
	return why
}

func (s *Sweep) refusals(run string) int {
	for _, r := range s.Refused {
		if r.Run == run {
			return r.Count
		}
	}
	return 0
}

// sweepKey tells one node's item from every other's: two nodes may use one id.
func sweepKey(agentID string, w WorkItem) string { return claimKey(agentID, w) + "\n" + w.ID }

// overdueID names one attempt's wait in one state, and starts the id of every
// question about it.
func overdueID(agentID string, w WorkItem, state string) string {
	if state == WaitUpstream {
		// One index serves every item, so all of them are one question.
		agentID, w = "", WorkItem{}
	}
	sum := sha256.Sum256([]byte(sweepKey(agentID, w) + "\n" + w.RunID + "\n" + strconv.Itoa(w.Attempts)))
	return overduePrefix + state + "-" + hex.EncodeToString(sum[:6])
}

// WaitKey is the key of w's wait in the node of agentID. Two nodes may hold one
// item id.
func WaitKey(agentID string, w WorkItem, state string) string { return overdueID(agentID, w, state) }

// questionID is the wait's own: a new wait asks again, and an answer about a run
// that still goes is not one about a run nothing can read.
func (x wait) questionID() string {
	id := x.Key + "-" + strconv.FormatInt(x.Since.Unix(), 36)
	if x.lost {
		id += "-lost"
	}
	return id
}

// overdueShape is questionID's: an item may itself be named overdue-something,
// and the questions other steps ask about it are not the sweep's.
var overdueShape = regexp.MustCompile(`^overdue-(ready|starting|running|review|upstream|landing|judge)-[0-9a-f]{12}-[0-9a-z]+(-lost)?$`)

// OverdueQuestion reports whether id is a question the sweep asked.
func OverdueQuestion(id string) bool { return overdueShape.MatchString(id) }

// asksAbout reports whether the sweep's question id is about w.
func asksAbout(id, agentID string, w WorkItem) bool {
	return OverdueQuestion(id) && slices.ContainsFunc([]string{WaitReady, WaitStarting, WaitRunning, WaitReview, WaitLanding, WaitJudge},
		func(state string) bool { return strings.HasPrefix(id, overdueID(agentID, w, state)+"-") })
}

// note keeps why the bound node's item was not started this cycle.
func (c *cycle) note(itemID string, err error) {
	if w, ok := c.state.Item(itemID); ok {
		c.noteAt(c.state.AgentID, w, err)
	}
}

func (c *cycle) noteAt(agentID string, w WorkItem, err error) {
	if c.why == nil {
		c.why = map[string]error{}
	}
	c.why[sweepKey(agentID, w)] = err
}

// noteReview keeps what the merge read said of one node's review item.
func (c *cycle) noteReview(s State, itemID string, err error) {
	if w, ok := s.Item(itemID); ok {
		c.noteAt(s.AgentID, w, err)
	}
}

var (
	errPROpen = errors.New("its pull request is open")
	errNoPR   = errors.New("its run names no pull request")
	// errStarted marks an item this cycle did start.
	errStarted = errors.New("started")
)

// heldBy is what holds the work err stopped, or "" for an error nothing will
// lift by itself.
func (c *cycle) heldBy(repo string, err error) string {
	var room *LaunchHeld
	switch {
	case err == nil:
		return ""
	case errors.As(err, &room):
		return room.By
	case errors.Is(err, ErrItemClaimed):
		return "another orchestrator's claim"
	}
	b := c.tick.Breakers
	deps := []Dependency{classify(err).Dependency}
	if errors.Is(err, ErrHeld) {
		deps = b.launchDeps(repo)
	}
	if d := b.open(deps...); d != "" {
		return "the " + string(d) + " breaker"
	}
	return ""
}

// open is the first of deps whose breaker is not closed.
func (b *Breakers) open(deps ...Dependency) Dependency {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, d := range deps {
		if e := b.deps[d]; e != nil && e.State != DepClosed {
			return d
		}
	}
	return ""
}

// refusedReissue counts a re-issue refused with err, and ends the attempt at the
// third once it is past its deadline, time on hold left out. An outage, a cap
// and a claim count for nothing. A run that was cancelled can never start, so its
// first refusal ends it. It reports whether the attempt ended.
func (c *cycle) refusedReissue(ctx context.Context, a Action, err error) (bool, error) {
	it, open := openIntentOf(c.state, a.ItemID)
	w, _ := c.state.Item(a.ItemID)
	if c.tick.sweep == nil || a.Kind != ActionReissue || !open || it.isBump() ||
		ctx.Err() != nil || canceled(err) || c.heldBy(w.Repo, err) != "" || classify(err).Kind != FailureWork {
		return false, nil
	}
	n := c.tick.sweep.refuse(w.ID, it.RunID)
	if !errors.Is(err, runstore.ErrCancelled) &&
		(n < maxRefusedReissues || c.now.Sub(waitedSince(c.tick.ClearSince, it.At, w.Repo)) < c.tick.Deadlines.ReadyDeadline()) {
		return false, nil
	}
	never, stopped := c.neverStarts(ctx, w, it.RunID)
	cause := c.tick.sweep.cause(it.RunID, brief(err.Error()), stopped)
	if !never {
		return false, nil
	}
	refused := "its re-issue was refused"
	if n > 1 {
		refused = fmt.Sprintf("%d re-issues were refused", n)
	}
	return c.giveUp(ctx, w, &it, OutcomeAbandoned, fmt.Sprintf("the run never started: %s: %s", refused, cause))
}

// neverStarted reports whether no run of runID has started. One may have since
// this cycle read it, or have no launch record; an answer that cannot be had is no.
func (c *cycle) neverStarted(ctx context.Context, w WorkItem, runID string) bool {
	return c.mayHaveStarted(ctx, w, runID) == nil
}

// mayHaveStarted is why neverStarted says no.
func (c *cycle) mayHaveStarted(ctx context.Context, w WorkItem, runID string) error {
	reports, err := c.tick.Runs.Runs(ctx, []string{runID})
	switch {
	case err != nil:
		return fmt.Errorf("its run could not be read: %w", err)
	case slices.ContainsFunc(reports, func(r RunReport) bool { return r.Started || !r.Deadline.IsZero() }):
		return errors.New("its run started meanwhile")
	case c.mayBeGoing(ctx, w.ID, runID):
		return c.why[sweepKey(c.state.AgentID, w)]
	}
	return nil
}

// neverStarts is neverStarted for an attempt about to be closed: the run is also
// kept from starting later (Tick.Fence), which stopped is about. It notes what
// stands in the way.
func (c *cycle) neverStarts(ctx context.Context, w WorkItem, runID string) (never, stopped bool) {
	if !c.neverStarted(ctx, w, runID) {
		return false, false
	}
	if c.tick.Fence == nil {
		return true, false
	}
	stopped, err := c.tick.Fence(ctx, w.Repo, runID)
	if err != nil {
		c.note(w.ID, notClosed{err})
	}
	return err == nil, stopped
}

// notClosed is why an attempt that is to be closed, and not started, is still open.
type notClosed struct{ error }

func (e notClosed) Unwrap() error { return e.error }

// mayBeGoing reports whether a run with no launch record has an execution, or
// the platform cannot say: closing its attempt would leave it running unseen.
func (c *cycle) mayBeGoing(ctx context.Context, itemID, runID string) bool {
	if c.tick.Executions == nil {
		return false
	}
	var going bool
	err := c.tick.Breakers.Call(func() (err error) {
		going, err = c.tick.Executions.RunGoing(ctx, runID)
		return err
	}, c.tick.Breakers.compute())
	if going {
		err = errors.New("an execution of it is running with no launch record")
	}
	if err == nil {
		return false
	}
	c.note(itemID, err)
	return true
}

// giveUp ends the bound node's attempt as outcome and its item as failed. The
// outcome is never `failed`, which a standing approval would retry with a paid
// run, and never `abandoned` for a run that started: what it pushed still counts.
// An attempt beside the item's work ends alone.
func (c *cycle) giveUp(ctx context.Context, w WorkItem, it *Intent, outcome Outcome, note string) (bool, error) {
	op := WorkItemOp{ID: w.ID, Note: &note}
	if it != nil {
		op.Intent = &IntentOp{ID: it.ID, Outcome: &outcome}
	}
	what, run := w.ID+" failed", w.RunID
	if it != nil && it.besides() {
		// Its end is not the item's: the item keeps its phase and its note.
		what, run, op.Note = fmt.Sprintf("the %s run of %s ended", it.Kind, w.ID), it.RunID, nil
		op.Phase = rebaseBack(c.state, w, *it, outcome)
		if it.Kind == IntentReview && w.Phase == PhaseReview {
			why := reviewNote(*it, note)
			op.Note = &why
		}
	} else if failed := PhaseFailed; w.Phase.CanMoveTo(failed) {
		op.Phase = &failed
	}
	next, ok, err := c.applyOrCompact(ctx, c.state, Patch{BaseRev: c.state.Rev, Ops: []Op{{Op: OpWorkItemUpsert, WorkItem: &op}}}, Actor{Class: Daemon, Now: c.now})
	if err != nil || !ok {
		return false, err
	}
	if err := c.commit(ctx, next); err != nil {
		return false, err
	}
	c.rep.Swept++
	c.say(ctx, Notification{Kind: NotifyRunFinished, Subject: run, Text: what + ": " + note})
	return true, nil
}

// wait is one item the sweep looked at.
type wait struct {
	WaitingItem
	// base starts the clock of an item first seen this cycle, and fixed is a
	// clock that never restarts.
	base     time.Time
	fixed    bool
	deadline time.Duration
	// ask is the question an overdue item asks; none is only shown.
	ask string
	// lost is a run nothing can report on: an answered question ends it.
	lost bool
	// asks is a hold that counts as overdue once it is old (heldLaunchLimit).
	asks bool
}

// sweep looks at every item of every node. A node this cycle did not get to, or
// no longer holds, keeps its clocks and its questions.
func (c *cycle) sweep(ctx context.Context) error {
	kept := c.tick.sweep
	if kept == nil || c.reports == nil || c.swept {
		return nil
	}
	c.swept = true
	c.settle()
	was := map[string]WaitingItem{}
	for _, e := range kept.Waiting {
		was[e.Key] = e
	}
	var waiting []WaitingItem
	var ops []Op
	var asked []Notification
	live, open := map[string]bool{}, map[string]bool{}
	asking := 0
	for _, d := range c.nodes[0].state.Decisions {
		if OverdueQuestion(d.ID) && !d.Resolved() {
			asking++
		}
	}
	for i := range c.nodes {
		c.bind(i)
		for _, w := range c.state.WorkItems {
			it, hasOpen := openIntentOf(c.state, w.ID)
			if hasOpen {
				open[it.RunID] = true
			}
			// An item the cycle did not reach is judged only by what is known of
			// it anyway: its run, or why it was not started.
			if started := hasOpen && c.reports[it.RunID].Started; !c.fresh || was[overdueID(c.state.AgentID, w, WaitJudge)].Item != "" && c.judgeStands(w) ||
				!c.carried[i] && !started && c.why[sweepKey(c.state.AgentID, w)] == nil {
				for _, state := range []string{WaitReady, WaitStarting, WaitRunning, WaitReview, WaitUpstream, WaitLanding, WaitJudge} {
					key := overdueID(c.state.AgentID, w, state)
					live[key] = true
					if e, ok := was[key]; ok && e.Item == w.ID {
						waiting = append(waiting, e)
					}
				}
				continue
			}
			x, ok := c.waits(w, was)
			if !ok {
				continue
			}
			x.Key, x.Item, x.Run = overdueID(c.state.AgentID, w, x.State), w.ID, w.RunID
			if hasOpen && it.besides() {
				x.Run = it.RunID
			}
			x.clock(was, c.now)
			if x.asks && c.now.Sub(x.Since) >= max(heldLaunchLimit, x.deadline) {
				x.HeldBy = ""
			}
			// Both of a run's questions stand while it is past its limit.
			live[strings.TrimSuffix(x.questionID(), "-lost")] = true
			x.Overdue = x.HeldBy == "" && c.now.Sub(x.Since) >= x.deadline
			x.HeldBy, x.Reason = brief(x.HeldBy), brief(x.Reason)
			waiting = append(waiting, x.WaitingItem)
			if !x.Overdue || x.ask == "" {
				continue
			}
			q, exists := c.nodes[0].state.Decision(x.questionID())
			switch {
			// Two nodes may hold one item id: one question asks for both.
			case slices.ContainsFunc(ops, func(op Op) bool { return op.Decision != nil && op.Decision.ID == x.questionID() }):
			case !exists && asking < maxSweepQuestions:
				asking++
				ops = append(ops, Op{Op: OpDecisionAdd, Decision: &DecisionOp{ID: x.questionID(), Question: x.ask, WaitingOn: OnPerson}})
				asked = append(asked, Notification{Kind: NotifyDecisionNeeded, Subject: x.questionID(), Text: x.ask})
			case exists && q.Resolved() && q.By != Daemon && x.lost:
				var attempt *Intent
				if hasOpen {
					attempt = &it
				}
				if _, err := c.giveUp(ctx, w, attempt, OutcomeCancelled, "a person closed the run: "+x.Reason); err != nil {
					return c.settled(err)
				}
				c.settle()
			}
		}
	}
	kept.Waiting = waiting
	kept.Refused = slices.DeleteFunc(kept.Refused, func(r RefusedReissues) bool { return !open[r.Run] })
	c.bind(0)
	if !c.fresh {
		return nil
	}
	for _, d := range c.state.Decisions {
		id := strings.TrimSuffix(d.ID, "-lost")
		if OverdueQuestion(id) && !d.Resolved() && !live[id] && !live[id[:strings.LastIndex(id, "-")]] {
			ops = append(ops, Op{Op: OpDecisionResolve, Resolve: &ResolveOp{ID: d.ID, Answer: "Closed by the daemon: the item moved on."}})
		}
	}
	if len(ops) == 0 {
		return nil
	}
	next, ok, err := c.applyOrCompact(ctx, c.state, Patch{BaseRev: c.state.Rev, Ops: ops}, Actor{Class: Daemon, Now: c.now})
	if err != nil || !ok {
		return c.settled(err)
	}
	if err := c.commit(ctx, next); err != nil {
		return c.settled(err)
	}
	c.rep.Swept += len(ops)
	c.settle()
	for _, n := range asked {
		c.say(ctx, n)
	}
	return nil
}

// clock sets Since: time spent held is not time overdue, so it restarts when a
// hold begins and when it ends.
func (x *wait) clock(was map[string]WaitingItem, now time.Time) {
	prev, seen := was[x.Key]
	switch {
	case x.fixed, !seen && x.HeldBy == "":
		x.Since = x.base
	// Once asked about, such a hold keeps its clock, and so its one question.
	case !seen, x.asks && !prev.AskSince, (prev.HeldBy == "") != (x.HeldBy == "") && !(prev.AskSince && prev.Overdue):
		x.Since = now
	default:
		x.Since, x.AskSince = prev.Since, prev.AskSince
	}
	x.AskSince = x.AskSince || x.asks
}

// waits is what the bound node's item waits on, and false for one that waits on
// nothing the daemon times: unapproved, behind a dependency, finished, bumping
// on its own timetable, or running inside its limit.
func (c *cycle) waits(w WorkItem, was map[string]WaitingItem) (wait, bool) {
	d := c.tick.Deadlines
	x := wait{base: c.now}
	id := safetext.Field(w.ID)
	it, open := openIntentOf(c.state, w.ID)
	why := c.why[sweepKey(c.state.AgentID, w)]
	switch {
	case open && it.Kind == IntentLand && c.tick.Caps.notMine(w) != "":
		return x, false
	case !open && c.judgeHas(w):
		return c.judgeWait(w, was), true
	case open && it.Kind == IntentLand, !open && c.landsItself(w) && (w.Landing != nil || !bumpOwed(w)):
		return c.landWait(w, was), true
	case open && it.isBump():
		return x, false
	case open:
		r := c.reports[it.RunID]
		if r.Finished {
			return x, false
		}
		if r.Started || !r.Deadline.IsZero() {
			return c.runs(w, it, r)
		}
		if w.Phase.Done() || errors.Is(why, errStarted) {
			return x, false
		}
		x.State, x.base, x.deadline = WaitStarting, it.At, d.ReadyDeadline()
		c.stopped(&x, w, why)
		// Recovery first: a refusal still being counted asks nobody.
		if n := c.tick.sweep.refusals(it.RunID); n == 0 || n >= maxRefusedReissues || x.asks || classify(why).Kind != FailureWork {
			x.ask = fmt.Sprintf("Run %s of %s never started: %s. Fix it, and the run starts by itself.", it.RunID, id, x.Reason)
			if SpecDigest(w) != it.SpecDigest {
				x.ask = fmt.Sprintf("%s was edited after its run %s began, and that run is not closed: %s. It closes by itself once that clears.", id, it.RunID, x.Reason)
			} else if errors.As(why, new(notClosed)) {
				x.ask = fmt.Sprintf("Run %s of %s is to be closed, and it may be starting: %s. It closes by itself once that clears.", it.RunID, id, x.Reason)
			} else if x.asks {
				x.ask = fmt.Sprintf("Run %s of %s is on hold for a day: %s. Once that clears, the run starts by itself.", it.RunID, id, x.Reason)
			}
		}
		return x, true
	case w.Phase == PhaseRunning:
		x.State, x.deadline, x.lost = WaitRunning, d.RunningDeadline(handMadeLimit), true
		x.Reason = "it reads running, and no attempt of it is open"
		x.ask = fmt.Sprintf("%s reads running, and no attempt of it is open. Answer to mark it failed.", id)
		return x, true
	case w.Phase == PhaseReview:
		if bumpOwed(w) {
			return x, false
		}
		x.State, x.deadline = WaitReview, d.ReviewDeadline()
		prev := was[overdueID(c.state.AgentID, w, WaitReview)]
		switch {
		case c.state.Holds(w.ID):
			x.HeldBy = "a person's hold"
		case why == nil:
			// The hosts are read on a cadence of their own.
			x.HeldBy, x.Reason = prev.HeldBy, prev.Reason
		default:
			x.HeldBy, x.Reason = c.heldBy(w.Repo, why), why.Error()
		}
		return x, true
	}
	if err := c.unreadUpstream[sweepKey(c.state.AgentID, w)]; err != nil {
		cross := maps.Clone(c.nodeCross[c.at])
		delete(cross, upstreamWait+w.ID)
		if _, ok := nextAttempt(c.state, cross, w); !ok {
			return x, false
		}
		x.State, x.deadline, x.Reason = WaitUpstream, unreadLimit, err.Error()
		x.ask = fmt.Sprintf("Items wait: their upstream runs cannot be looked up: %s. They go on by themselves once it reads.", brief(err.Error()))
		return x, true
	}
	if !c.ready(w) {
		if !c.spentUncounted(w) {
			return x, false
		}
		x.State, x.Reason, x.HeldBy = WaitJudge, "its approval is used up", "a new approval"
		if c.state.SchemaVersion < 10 {
			x.HeldBy = "fugaro update, then a new approval"
		}
		return x, true
	}
	x.State, x.deadline = WaitReady, d.ReadyDeadline()
	c.stopped(&x, w, why)
	if x.HeldBy == "" && why == nil && !c.counts.Room(c.tick.Caps, c.planned) {
		x.HeldBy = "a cap on running or started runs"
	}
	x.ask = fmt.Sprintf("%s is approved and did not start: %s. Fix it, and it starts by itself.", id, x.Reason)
	return x, true
}

// bumpOwed reports whether a release bump, on its own timetable, is still due.
func bumpOwed(w WorkItem) bool {
	return len(w.PublicationsFrom) > 0 && (w.Bump == nil || !w.Bump.Done)
}

// spentUncounted reports whether the item failed under an approval that stored no
// run limit and is used up, which no step of this release goes on from.
func (c *cycle) spentUncounted(w WorkItem) bool {
	return w.Phase == PhaseFailed && w.RunID != "" && w.Approved == nil && w.SpentApprovalAt != nil && !counted(w) &&
		!c.state.Holds(w.ID) && !stalledAsked(c.state, w) && c.tick.Caps.notMine(w) == "" && !c.ladderGoing(ladderRun(w))
}

// ready reports whether only the daemon, or a person's hold, keeps the bound
// node's item from starting.
func (c *cycle) ready(w WorkItem) bool {
	s := c.state
	if s.Holds(w.ID) {
		s = s.Clone()
		delete(s.Facts, HoldFactKey(w.ID))
		delete(s.Facts, HoldFactKey(w.SplitFrom))
	}
	_, ok := nextAttempt(s, c.nodeCross[c.at], w)
	return ok
}

// stopped fills in what holds an unstarted item, or why nothing started it.
func (c *cycle) stopped(x *wait, w WorkItem, why error) {
	if why == nil {
		for _, r := range c.rep.UnreadableRepos {
			if r.Repo == w.Repo {
				why = &r
			}
		}
	}
	x.Reason = "nothing says why"
	if why != nil {
		x.Reason = brief(why.Error())
	}
	switch {
	case c.state.Holds(w.ID):
		x.HeldBy = "a person's hold"
	case c.tick.Caps.KillSwitch:
		x.HeldBy = "launches are switched off"
	case c.paused:
		x.HeldBy = "a question that pauses the project"
	case OverCap(c.state):
		x.HeldBy = "the size cap of its node"
	case c.tick.Caps.notMine(w) != "":
		x.HeldBy = HeldByApprover + c.tick.Caps.notMine(w) + " starts it"
	default:
		x.HeldBy = c.heldBy(w.Repo, why)
		var held *LaunchHeld
		x.asks = errors.As(why, &held) && held.AskPerson
	}
}

// HeldByApprover starts the HeldBy of an item another person approved; their
// name and " starts it" follow. A reader tells such an item by it.
const HeldByApprover = "its approver: only a daemon of "

// runs is waits for an attempt whose run started. Its clock is the end of the
// run's own limit.
func (c *cycle) runs(w WorkItem, it Intent, r RunReport) (wait, bool) {
	x := wait{WaitingItem: WaitingItem{State: WaitRunning}}
	end := r.Deadline
	if end.IsZero() {
		end = it.At.Add(handMadeLimit)
	}
	over := !c.now.Before(end.Add(c.tick.Deadlines.RunningDeadline(0)))
	x.base, x.fixed = end, true
	id := safetext.Field(w.ID)
	closes := "mark the item failed"
	if it.besides() {
		closes = "close that run"
	}
	switch {
	case !over && r.Pause != nil:
		x.base = it.At
		x.HeldBy = "a pause until " + time.UnixMilli(r.Pause.ResumeAt).UTC().Format(time.RFC3339)
		return x, true
	case !over:
		return x, false
	case r.Pause != nil && (c.tick.Caps.KillSwitch || c.paused):
		x.HeldBy = "launches are switched off"
	case r.Pause != nil:
		x.Reason = "it paused, and its resume has not finished"
		x.ask = fmt.Sprintf("Run %s of %s paused, and its resume has not finished. Look at the run; answer to %s.", it.RunID, id, closes)
		x.lost = true
	case r.ExecutionErr != nil:
		x.HeldBy, x.Reason = c.heldBy(w.Repo, r.ExecutionErr), brief(r.ExecutionErr.Error())
		x.ask = fmt.Sprintf("Run %s of %s is past its deadline and cannot be read: %s. Stop it, then answer to %s.", it.RunID, id, x.Reason, closes)
		x.lost = true
	default:
		x.Reason = "it still runs past its own limit"
		x.ask = fmt.Sprintf("Run %s of %s still runs past its own limit. Stop it: fugaro cancel %s", it.RunID, id, it.RunID)
	}
	return x, true
}
