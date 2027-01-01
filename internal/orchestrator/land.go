// The daemon's landing step (docs/orchestrator-reliability/spec.md, R3, D4974,
// D4981): LandGate decides, this file asks and acts.
//
// A merge cannot be taken back, so its intent is committed first, and a landing
// that was cut short asks the host what happened before it merges anything.

package orchestrator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// The steps WorkItem.Landing names. Absent is a pull request still at the gates.
const (
	LandStepMerge   = "merge"   // the intent is committed, and the merge may have been asked for
	LandStepPerson  = "person"  // the gates need a person
	LandStepRefused = "refused" // the host refused to merge; only a person's answer tries again
	// A draft the judge lands (move_land.go): its intent is committed and it may
	// have been marked ready, and then it was seen ready.
	LandStepReadying = "readying"
	LandStepReady    = "ready"
	// A called-off landing that another daemon may still have been marking ready:
	// its draft is looked at once more.
	LandStepCalledOff = "called-off"
)

const (
	// landEvery is how often one waiting pull request is read, and landHandedEvery
	// how often one a person was asked about.
	landEvery       = time.Minute
	landHandedEvery = 10 * time.Minute
	// landRetry is between two merges of one pull request: the credentials service
	// gives one repository ten merges an hour.
	landRetry = 10 * time.Minute
)

// LandMerge is one merge, bound to the head, base and branch the gates passed.
type LandMerge struct {
	Repo, HeadSHA, Base, Branch string
	Number                      int
}

// LandHost is what the landing step asks outside the state.
type LandHost interface {
	// LandFacts fills in what comes from the run's record and from the host: the
	// groups of LandFacts from Outcome to SecurityRead. The pull request's state and
	// head are there for one that is no longer open too. An error says they could
	// not be read; it is never an answer about the pull request. Without tasks the
	// rigor is not known.
	LandFacts(ctx context.Context, repo, runID string, tasks ...TaskPin) (LandFacts, error)
	// LandStanding reads the published policy afresh, and what stops every landing
	// of repo: a kill switch, a hold, or the orchestrator turned off. "" is nothing.
	LandStanding(ctx context.Context, repo string) (policy projectpolicy.LandingPolicy, stopped string, err error)
	// LandReview is the signed review ask names, once its signature is verified.
	// ErrReviewUnread may pass on a later try, and ErrReviewMoved is a genuine
	// review of another commit or base; any other error is no review.
	LandReview(ctx context.Context, ask ReviewAsk) (LandReview, error)
	// LandJudged is the judge's signed word to land, once verified for the run, the
	// task, the pull request, the head and the base ask names. ErrJudgeUnread may
	// pass on a later try; any other error is no word.
	LandJudged(ctx context.Context, ask ReviewAsk) (LandJudged, error)
	// SetDraft marks the pull request a draft, or ready for review, while it is at
	// m's head. ErrMergeRefused is as Merge's.
	SetDraft(ctx context.Context, m LandMerge, draft bool) error
	// Merge merges at exactly m's head. ErrMergeRefused is the host's own word that
	// it will not; any other error leaves the outcome unknown.
	Merge(ctx context.Context, m LandMerge) (gitprov.MergeOutcome, error)
}

// TaskPin is a run and the digest of the task that the daemon gave it.
type TaskPin struct {
	RunID  string
	Digest Digest
}

// TaskPins are the tasks that say which rigor the item's pull request was asked
// for: its newest run's, and that of the run that opened it.
func TaskPins(s State, itemID string) []TaskPin {
	run := landRun(s, itemID)
	pins := []TaskPin{{run.RunID, run.TaskDigest}}
	if run.PR != 0 {
		opener := openerOf(s, run)
		pins = append(pins, TaskPin{opener.RunID, opener.TaskDigest})
	}
	return pins
}

// LandSeams is what one cycle lands through. With no Host nothing lands.
type LandSeams struct {
	Host LandHost
	// Policy is the published landing policy as this cycle read it. It only picks
	// the items worth asking about; LandStanding's is the one that lands.
	Policy projectpolicy.LandingPolicy
	kept   *landMemory
}

// landMemory is when each item was last read and last merged, and when it was
// first seen cancelled. A restart forgets it, which costs one read, or for a
// cancelled one another wait.
type landMemory struct{ read, merged, readied, redrafted, cancelled map[string]time.Time }

func (s *LandSeams) memory() *landMemory {
	if s.kept == nil {
		s.kept = &landMemory{read: map[string]time.Time{}, merged: map[string]time.Time{},
			readied: map[string]time.Time{}, redrafted: map[string]time.Time{}, cancelled: map[string]time.Time{}}
	}
	return s.kept
}

// landNote is what this cycle learned of one landing, for the sweep.
type landNote struct {
	reason, held string
	// asks is a hold that is asked about after a day (heldLaunchLimit).
	asks bool
}

func (c *cycle) noteLanding(w WorkItem, n landNote) {
	if c.landing == nil {
		c.landing = map[string]landNote{}
	}
	c.landing[sweepKey(c.state.AgentID, w)] = n
}

// noteWait notes a wait, unless a person was asked already: for them it is no new
// reason, and it would ask again.
func (c *cycle) noteWait(w WorkItem, n landNote) {
	if !handed(landingOf(c.state, w)) {
		c.noteLanding(w, n)
	}
}

// landError is the note an error leaves.
func (c *cycle) landError(w WorkItem, err error) {
	n := landNote{reason: brief(err.Error()), held: c.heldBy(w.Repo, err)}
	var a *httpjson.ServiceAnswer
	if errors.As(err, &a) && a.Reason == reasonRateLimited {
		n.held, n.asks = "a limit on merges", true
	}
	var room *LaunchHeld
	n.asks = n.asks || errors.As(err, &room) && room.AskPerson || errors.Is(err, ErrReviewUnread) || errors.Is(err, ErrJudgeUnread)
	c.noteWait(w, n)
}

// landsItself reports whether the landing step has the bound node's item, so
// nothing else may act on it. Under the manual policy it has one only once a
// person said to land it.
func (c *cycle) landsItself(w WorkItem) bool {
	l := &c.tick.Land
	return l.Host != nil && c.state.SchemaVersion >= 10 && w.Phase == PhaseReview && c.tick.Caps.notMine(w) == "" &&
		(!landsByHand(l.Policy) || w.Land != nil)
}

// landRun is the run whose work would land: the item's newest that is no review,
// judge or landing and was not abandoned.
func landRun(s State, itemID string) Intent {
	var run Intent
	for _, it := range s.Intents {
		if IntentItem(it.ID) == itemID && !it.Judges() && it.Kind != IntentLand && it.Outcome != OutcomeAbandoned &&
			(run.ID == "" || IntentAttempt(it.ID) > IntentAttempt(run.ID)) {
			run = it
		}
	}
	run.Base = openedOn(s, run)
	return run
}

// openedOn is the base of the pull request that it works on. A follow-up's own
// is from the record of the run before it, which that run can rewrite, so the
// run that opened the pull request says. Without one there is no base, and the
// gate asks a person.
func openedOn(s State, it Intent) string { return openerOf(s, it).Base }

// openerOf is the run that opened the pull request that it works on, zero for none.
func openerOf(s State, it Intent) Intent {
	if it.PR == 0 {
		return it
	}
	var opener Intent
	newest := 0
	for _, o := range s.Intents {
		if o.PR == 0 && o.Base != "" && !o.Judges() && o.Kind != IntentLand && IntentItem(o.ID) == IntentItem(it.ID) &&
			IntentAttempt(o.ID) < IntentAttempt(it.ID) && IntentAttempt(o.ID) > newest {
			opener, newest = o, IntentAttempt(o.ID)
		}
	}
	return opener
}

// landingOf is where the item's landing stands, zero for none. One from before
// the item's newest run is about work that is no longer there.
func landingOf(s State, w WorkItem) Landing {
	if w.Landing == nil || w.Landing.At.Before(landRun(s, w.ID).At) {
		return Landing{}
	}
	return *w.Landing
}

func handed(l Landing) bool { return l.Step == LandStepPerson || l.Step == LandStepRefused }

// land is one cycle's turn at every landing of every node. What fails for one
// item is that item's; only a write the store refused ends the cycle.
func (c *cycle) land(ctx context.Context) error {
	if c.tick.Land.Host == nil {
		return nil
	}
	for i := range c.nodes {
		c.bind(i)
		if c.state.SchemaVersion < 10 {
			continue
		}
		for _, w := range slices.Clone(c.state.WorkItems) {
			if !c.fresh {
				break
			}
			if err := c.landItem(ctx, w); err != nil {
				return err
			}
		}
		c.settle()
	}
	c.bind(0)
	return nil
}

func (c *cycle) landItem(ctx context.Context, w WorkItem) error {
	it, open := openIntentOf(c.state, w.ID)
	if open && it.Kind != IntentLand || c.tick.Caps.notMine(w) != "" {
		return nil
	}
	if _, ok := c.tick.Land.memory().readied[sweepKey(c.state.AgentID, w)]; ok && !open {
		return c.takeBackDraft(ctx, w)
	}
	if last := landingOf(c.state, w); last.Step == LandStepCalledOff && !open {
		// By then a call that was under way has been answered.
		if c.now.Before(last.At.Add(landRetry)) {
			return nil
		}
		return c.takeBackDraft(ctx, w)
	}
	if !open && c.movesHave(w) {
		return nil
	}
	ours := c.landsItself(w)
	if !open && !ours {
		if w.Landing == nil {
			return nil
		}
		_, err := c.writeLanding(ctx, WorkItemOp{ID: w.ID, Landing: &Landing{}})
		return err
	}
	key, mem, at := sweepKey(c.state.AgentID, w), c.tick.Land.memory(), landingOf(c.state, w)
	if ours {
		if held := c.landHeld(w); held != "" {
			c.noteWait(w, landNote{held: held})
			return nil
		}
		if at.Step == LandStepRefused && !c.saidSince(w, at.At) {
			return nil
		}
	}
	every := landEvery
	if handed(at) {
		every = landHandedEvery
	}
	if last, ok := mem.read[key]; ok && c.now.Before(last.Add(every)) && !c.saidSince(w, last) {
		return nil
	}
	mem.read[key] = c.now
	if !ours {
		return c.closeLanding(ctx, w, it)
	}

	host := c.tick.Land.Host
	if _, stopped, err := host.LandStanding(ctx, w.Repo); err != nil {
		c.landError(w, err)
		return nil
	} else if stopped != "" {
		c.noteWait(w, landNote{held: stopped})
		return nil
	}
	for {
		f, err := c.landFacts(ctx, w)
		if err != nil {
			c.landError(w, err)
			return nil
		}
		if open && f.Read.PR.State == gitprov.PRMerged {
			return c.landed(ctx, w, it, f)
		}
		if open && f.Read.PR.Number <= 0 {
			// Whether the merge happened is not known, so the intent stays.
			c.landError(w, cmp.Or(f.ReadErr, errors.New("its pull request could not be read from its host")))
			return nil
		}
		unreviewed := c.readReview(ctx, w, &f)
		if c.readJudged(ctx, w, &f); errors.Is(f.JudgeErr, ErrJudgeUnread) {
			c.landError(w, f.JudgeErr)
			return nil
		}
		// Last, so that nothing changed since is missed: what may stop it, then the node.
		policy, stopped, err := host.LandStanding(ctx, w.Repo)
		if err != nil {
			c.landError(w, err)
			return nil
		}
		if stopped != "" {
			c.noteWait(w, landNote{held: stopped})
			return nil
		}
		f.Policy = policy
		if landsByHand(policy) && w.Land == nil {
			// Nobody is asked: the pull request is in review again, as under manual.
			if open {
				return c.callOffLanding(ctx, w, it, f, "the landing policy went back to manual")
			}
			return nil
		}
		if open {
			back, etag, err := c.nodes[c.at].store.Load(ctx)
			if err != nil {
				c.fresh = false
				return err
			}
			if back.Rev != c.state.Rev {
				c.state, c.etag = back, etag
				delete(mem.read, key)
				if _, still := openIntentOf(back, w.ID); mem.readied[key].IsZero() || still {
					return nil
				}
				return c.takeBackDraft(ctx, w)
			}
		}
		verdict, why := c.landGate(f, w)
		if (verdict == LandNow || verdict == LandNeedsReview) && errors.Is(unreviewed, ErrReviewUnread) {
			c.landError(w, unreviewed)
			return nil
		}
		if verdict == LandNeedsReview && open {
			return c.callOffLanding(ctx, w, it, f, why)
		}
		if verdict == LandNeedsReview {
			return c.seekReview(ctx, w, f, unreviewed)
		}
		if verdict != LandNow {
			return c.notLanded(ctx, w, it, open, f, verdict, why)
		}
		if open && (f.Read.PR.Draft || landingOf(c.state, w).Step == LandStepReadying) {
			on, err := c.readyLanding(ctx, w, it, f)
			if err != nil || !on {
				return err
			}
			w, _ = c.state.Item(w.ID)
			continue
		}
		if open {
			return c.mergeLanding(ctx, w, it, f)
		}
		if other := c.landingInto(w, f.Read.PR.Base); other != "" {
			c.noteWait(w, landNote{reason: "one pull request lands into " + clip(f.Read.PR.Base) + " at a time", held: "the landing of " + other, asks: true})
			return nil
		}
		if open, err = c.beginLanding(ctx, w, f); err != nil || !open {
			return err
		}
		w, _ = c.state.Item(w.ID)
		it, _ = openIntentOf(c.state, w.ID)
	}
}

// landHeld is what this cycle already knows stops the item's landing.
func (c *cycle) landHeld(w WorkItem) string {
	switch {
	case c.state.Holds(w.ID):
		return "a person's hold"
	case c.tick.Caps.KillSwitch:
		return "launches are switched off"
	case c.paused:
		return "a question that pauses the project"
	case OverCap(c.state):
		return "the size cap of its node"
	}
	return ""
}

// saidSince reports whether a person gave the word to land, or answered a
// question about the landing, after t.
func (c *cycle) saidSince(w WorkItem, t time.Time) bool { return c.saidAt(w).After(t) }

// saidAt is when a person last did, zero for never.
func (c *cycle) saidAt(w WorkItem) time.Time {
	var at time.Time
	if w.Land != nil {
		at = w.Land.At
	}
	for _, d := range c.nodes[0].state.Decisions {
		if d.Resolved() && d.By != Daemon && d.ResolvedAt.After(at) && asksAbout(d.ID, c.state.AgentID, w) {
			at = *d.ResolvedAt
		}
	}
	return at
}

// landFacts is the host's part of the facts, with what the state says beside it.
func (c *cycle) landFacts(ctx context.Context, w WorkItem) (LandFacts, error) {
	run := landRun(c.state, w.ID).RunID
	read := run
	if read == "" {
		read = w.RunID
	}
	f, err := c.tick.Land.Host.LandFacts(ctx, w.Repo, read, TaskPins(c.state, w.ID)...)
	f.Now, f.Running, f.State, f.ItemID, f.Cross, f.RunID = c.now, true, c.state, w.ID, c.cross, run
	return f, err
}

// landGate is LandGate, and what the state's own rules would refuse at the write.
func (c *cycle) landGate(f LandFacts, w WorkItem) (LandVerdict, string) {
	for _, id := range slices.Concat(w.DependsOn, w.Upstreams()) {
		phase := f.Cross[id]
		if up, ok := f.State.Item(id); ok {
			phase = up.Phase
		}
		if phase == PhaseCancelled {
			return LandNeedsPerson, "It waits for " + clip(id) + ", which was cancelled: merge it by hand, or close it."
		}
	}
	verdict, why := LandGate(f)
	if verdict != LandNow && verdict != LandNeedsReview {
		return verdict, why
	}
	at, ok := ladderCoveredAt(w)
	if covered, had := ladderCoveredDigest(f.State, w, at); !ok || !had || covered != SpecDigest(w) {
		return LandNeedsPerson, "The task was edited after its run: compare the two, then merge it by hand."
	}
	return verdict, why
}

// landingInto names another item whose landing into base of w's repository is
// not settled. One that a person has no longer holds the others up.
func (c *cycle) landingInto(w WorkItem, base string) string {
	for _, s := range c.states() {
		for _, it := range s.Intents {
			if it.Kind != IntentLand || it.Outcome != "" || it.Base != base {
				continue
			}
			if o, ok := s.Item(IntentItem(it.ID)); ok && strings.EqualFold(o.Repo, w.Repo) && !c.personHas(s, o, it) {
				return clip(o.ID)
			}
		}
	}
	return ""
}

// personHas reports whether a begun landing waits on a person: a question asked
// since it began is open, or it is old and stopped by what nobody is asked about.
// An older question is not about this one: its ID has the item's attempts in it.
func (c *cycle) personHas(s State, w WorkItem, it Intent) bool {
	if c.now.Sub(it.At) >= c.tick.Deadlines.LandingDeadline() && (s.Holds(w.ID) || OverCap(s) || c.tick.Caps.notMine(w) != "") {
		return true
	}
	return slices.ContainsFunc(c.nodes[0].state.Decisions, func(d Decision) bool {
		return !d.Resolved() && asksAbout(d.ID, s.AgentID, w)
	})
}

// beginLanding commits the intent. It reports whether the node took it.
func (c *cycle) beginLanding(ctx context.Context, w WorkItem, f LandFacts) (bool, error) {
	run, err := c.tick.Mint(c.now)
	if err != nil {
		c.landError(w, err)
		return false, nil
	}
	approved, _ := ladderCoveredAt(w)
	digest := SpecDigest(w)
	id := IntentID(w.ID, attemptsCommitted(c.state, w.ID)+1)
	step := LandStepMerge
	if f.Read.PR.Draft {
		step = LandStepReadying
	}
	ok, err := c.writeLanding(ctx, WorkItemOp{ID: w.ID,
		Landing: &Landing{Step: step, At: c.now},
		Intent:  &IntentOp{ID: id, RunID: &run, SpecDigest: &digest, ApprovalAt: &approved, Kind: IntentLand, PR: f.Read.PR.Number, Base: f.Read.PR.Base}})
	if ok {
		c.auditLanding(ctx, run, "land-gates", fmt.Sprintf("%s: every gate passed for pull request %d at %s", w.ID, f.Read.PR.Number, f.PushedHead))
	}
	return ok, err
}

// mergeLanding merges, and where the answer is not plainly "done" asks the host.
func (c *cycle) mergeLanding(ctx context.Context, w WorkItem, it Intent, f LandFacts) error {
	key, mem, pr := sweepKey(c.state.AgentID, w), c.tick.Land.memory(), f.Read.PR
	if last, ok := mem.merged[key]; ok && c.now.Before(last.Add(landRetry)) {
		return nil
	}
	mem.merged[key] = c.now
	outcome, merr := c.tick.Land.Host.Merge(ctx, LandMerge{Repo: w.Repo, Number: pr.Number, HeadSHA: f.PushedHead, Base: pr.Base, Branch: pr.SourceBranch})
	if errors.Is(merr, ErrHeld) {
		delete(mem.merged, key)
		c.landError(w, merr)
		return nil
	}
	said := string(outcome)
	if merr != nil {
		said = brief(merr.Error())
	}
	c.auditLanding(ctx, it.RunID, "land-merge", fmt.Sprintf("%s: pull request %d: %s", w.ID, pr.Number, said))
	if merr == nil && outcome == gitprov.MergeDone {
		f.Read.PR.State = gitprov.PRMerged
		return c.landed(ctx, w, it, f)
	}
	now, err := c.landFacts(ctx, w)
	refused := errors.Is(merr, gitprov.ErrMergeRefused) || errors.Is(merr, gitprov.ErrNoMergeMint)
	switch {
	case err == nil && now.Read.PR.State == gitprov.PRMerged:
		return c.landed(ctx, w, it, now)
	case refused && err == nil && now.Read.PR.State == gitprov.PROpen:
		delete(mem.merged, key)
		c.noteLanding(w, landNote{reason: fmt.Sprintf("pull request %d could not be merged: %s", pr.Number, said)})
		return c.endLanding(ctx, w, it, OutcomeRefused, false, &Landing{Step: LandStepRefused, At: c.now}, said)
	case merr != nil:
		c.landError(w, merr)
	default:
		c.noteLanding(w, landNote{reason: "the host has not finished merging it"})
	}
	return nil
}

// notLanded is an answer other than "land". A landing already begun ends: the
// host was just asked, and it is not merged.
func (c *cycle) notLanded(ctx context.Context, w WorkItem, it Intent, open bool, f LandFacts, verdict LandVerdict, why string) error {
	at, pr := landingOf(c.state, w), f.Read.PR.Number
	if verdict == LandWait {
		n := landNote{reason: fmt.Sprintf("pull request %d: %s", pr, why)}
		switch known := f.ReadErr == nil && f.Read.Conflict == gitprov.LandConflictNone; {
		case known && len(landUpstreams(f, w)) > 0:
			n.held, n.asks = "its upstream", true
		case f.ReadErr != nil:
			n.held = c.heldBy(w.Repo, f.ReadErr)
		case known && f.Read.Checks == gitprov.LandChecksPending && f.Read.ChecksMoving:
			n.held, n.asks = "its running checks", true
		}
		c.noteWait(w, n)
		// One marked ready stays so until it lands or a person is asked.
		if open && !(markedReady(at) && f.Read.PR.State == gitprov.PROpen) {
			return c.endLanding(ctx, w, it, OutcomeCancelled, false, &Landing{}, why)
		}
		return nil
	}
	if moved, err := c.toMoves(ctx, w, it, open, f, verdict, why); moved || err != nil {
		return err
	}
	c.noteLanding(w, landNote{reason: fmt.Sprintf("pull request %d: %s", pr, why)})
	step := &Landing{Step: LandStepPerson, At: c.now}
	if open {
		return c.endLanding(ctx, w, it, OutcomeCancelled, false, step, why)
	}
	if at.Step == LandStepPerson {
		return nil
	}
	ok, err := c.writeLanding(ctx, WorkItemOp{ID: w.ID, Landing: step})
	if ok {
		c.auditLanding(ctx, w.ID, "land-person", fmt.Sprintf("pull request %d (%s): %s", pr, verdict, why))
	}
	return err
}

// landed writes a merge down. It is this landing's only at the head the gates
// passed; the item is done either way.
func (c *cycle) landed(ctx context.Context, w WorkItem, it Intent, f LandFacts) error {
	if why := notTheItems(f, w, landRun(c.state, w.ID)); f.Read.PR.Number != it.PR || why != "" {
		why = fmt.Sprintf("pull request %d is merged, and is not what was to land: settle it by hand", f.Read.PR.Number)
		c.noteLanding(w, landNote{reason: why})
		return c.endLanding(ctx, w, it, OutcomeCancelled, false, &Landing{Step: LandStepPerson, At: c.now}, why)
	}
	outcome, said := OutcomeSucceeded, "merged at "+f.PushedHead
	if f.PushedHead == "" || !gitprov.SameCommit(f.Read.PR.HeadSHA, f.PushedHead) {
		outcome, said = OutcomeCancelled, "somebody else merged it, at another commit"
	}
	if filed, err := c.fileFollowUps(ctx, w, it, f); err != nil || !filed {
		return err
	}
	return c.endLanding(ctx, w, it, outcome, true, &Landing{}, said)
}

// closeLanding settles a landing of an item that left review, or whose policy
// went back to manual: no merge is asked for, only what became of the last one.
// A cancelled item must not stay so once it merged, so it waits for the host.
func (c *cycle) closeLanding(ctx context.Context, w WorkItem, it Intent) error {
	f, err := c.landFacts(ctx, w)
	step, cancelled := landingOf(c.state, w), w.Phase == PhaseCancelled
	key, mem := sweepKey(c.state.AgentID, w), c.tick.Land.memory()
	if _, seen := mem.cancelled[key]; cancelled && !seen {
		// Nothing says when the last merge was asked for, but it was before this.
		mem.cancelled[key] = c.now
	}
	late := func(since time.Time) bool { return c.now.Sub(since) >= c.tick.Deadlines.LandingDeadline() }
	switch {
	case err == nil && f.Read.PR.State == gitprov.PRMerged:
		return c.landed(ctx, w, it, f)
	case err == nil && cancelled && f.Read.PR.State == gitprov.PROpen && step.Step != LandStepReadying && !late(mem.cancelled[key]):
		c.noteLanding(w, landNote{reason: "it was cancelled, and a merge may still be under way", held: "the host's last answer"})
	case err == nil && f.Read.PR.Number > 0, late(it.At) && !markedReady(step) && !cancelled:
		return c.callOffLanding(ctx, w, it, f, "the landing was called off")
	case cancelled:
		c.landError(w, fmt.Errorf("whether it merged cannot be read yet: %w", cmp.Or(err, f.ReadErr, errors.New("its host named no pull request"))))
	case err != nil:
		c.landError(w, err)
	case markedReady(step):
		c.landError(w, errors.New("its pull request could not be read from its host"))
	}
	return nil
}

// endLanding closes the intent, and with a merge the item.
func (c *cycle) endLanding(ctx context.Context, w WorkItem, it Intent, outcome Outcome, merged bool, step *Landing, said string) error {
	op := WorkItemOp{ID: w.ID, Landing: step, Intent: &IntentOp{ID: it.ID, Outcome: &outcome}}
	if done := PhaseDone; merged && w.Phase != PhaseDone && c.state.CanMove(w.Phase, done) {
		op.Phase = &done
		if w.Phase == PhaseCancelled {
			note := fmt.Sprintf("Pull request %d merged before the cancel reached it.", it.PR)
			op.Note = &note
		}
	}
	ok, err := c.writeLanding(ctx, op)
	if !ok {
		return err
	}
	if err == nil {
		delete(c.tick.Land.memory().readied, sweepKey(c.state.AgentID, w))
	}
	if op.Phase != nil {
		c.rep.Landed++
	}
	c.auditLanding(ctx, it.RunID, "land-end", fmt.Sprintf("%s: pull request %d: %s: %s", w.ID, it.PR, outcome, said))
	return nil
}

// writeLanding is one write of the landing step. A patch the state refuses is
// the item's failure; a write the store refuses is the cycle's.
func (c *cycle) writeLanding(ctx context.Context, op WorkItemOp) (bool, error) {
	next, ok, err := c.applyOrCompact(ctx, c.state, Patch{BaseRev: c.state.Rev, Ops: []Op{{Op: OpWorkItemUpsert, WorkItem: &op}}}, Actor{Class: Daemon, Now: c.now})
	switch {
	case err != nil && !c.fresh:
		return false, err
	case err != nil:
		c.rep.LandErr = errors.Join(c.rep.LandErr, fmt.Errorf("%s: %w", op.ID, err))
		if w, found := c.state.Item(op.ID); found {
			c.landError(w, err)
		}
		return false, nil
	case !ok:
		return false, nil
	}
	return true, c.commit(ctx, next)
}

func (c *cycle) auditLanding(ctx context.Context, subject, transition, text string) {
	if c.tick.Audit == nil {
		return
	}
	if _, err := c.tick.Audit.Append(ctx, Entry{Subject: subject, Transition: transition, Text: brief(text)}); err != nil {
		c.rep.LandErr = errors.Join(c.rep.LandErr, err)
	}
}

// landWait is waits for an item the landing step has.
func (c *cycle) landWait(w WorkItem, was map[string]WaitingItem) wait {
	d, at := c.tick.Deadlines, landingOf(c.state, w)
	x := wait{WaitingItem: WaitingItem{State: WaitReview}, base: c.now, deadline: d.ReviewDeadline()}
	if at.Step != "" {
		x.State, x.base, x.deadline = WaitLanding, at.At, d.LandingDeadline()
	}
	prev := was[overdueID(c.state.AgentID, w, x.State)]
	if handed(at) && prev.Since.Before(at.At.Truncate(time.Second)) {
		// What the sweep kept is an earlier step's, and so is the question it asked.
		prev, x.fixed = WaitingItem{}, true
	}
	// Hosts are read on a cadence, so most cycles know only the last answer.
	n, read := c.landing[sweepKey(c.state.AgentID, w)]
	if !read {
		n = landNote{reason: prev.Reason, held: prev.HeldBy}
	}
	x.Reason, x.HeldBy, x.asks = n.reason, n.held, n.asks || markedReady(at)
	id, why := safetext.Field(w.ID), strings.TrimSuffix(brief(n.reason), ".")
	said := c.saidAt(w)
	// answered is a person's answer to this step that no later question follows.
	answered := handed(at) && said.After(at.At) && !said.Before(prev.Since)
	if !handed(at) && !prev.Since.IsZero() && said.After(prev.Since) {
		x.base, x.fixed = said, true
	}
	switch {
	case w.Phase == PhaseCancelled:
		x.ask = fmt.Sprintf("%s was cancelled while it landed: %s.", id, cmp.Or(why, "what became of it is not known yet"))
	case why == "" && at.Step == LandStepRefused:
		// The step was stored and its reason was not: a cycle may end between them.
		x.deadline = 0
		x.ask = id + ": the host refused the merge. Look at the pull request, then answer to try again."
	case why == "" && at.Step == LandStepPerson:
		// The next read says why; this asks only if none does before the deadline.
		x.ask = id + " needs a person to land. Look at its pull request, then answer to try again."
	case why == "" && markedReady(at):
		x.ask = id + " was marked ready for review and has not landed. Look at its pull request; it lands by itself once nothing holds it."
	case why == "":
	case handed(at):
		x.deadline, x.HeldBy, x.asks = 0, "", false
		if prev.Reason != "" && prev.Reason != brief(n.reason) || read && answered && (said.After(prev.Since) || !prev.Overdue) {
			// Another reason is another question, and so is one an answer did not change.
			x.base, x.fixed = c.now, true
		}
		x.ask = fmt.Sprintf("%s, %s.", id, why)
		if at.Step == LandStepRefused {
			x.ask = fmt.Sprintf("%s, %s. Fix that, then answer to try again.", id, why)
		}
	default:
		x.ask = fmt.Sprintf("%s has not landed: %s. It lands by itself once that clears.", id, why)
	}
	if answered && !read {
		// It only waits now, which is no reason to ask at once, nor never again.
		x.base, x.fixed, x.deadline = said, true, d.LandingDeadline()
		x.ask = id + " has not landed since the last answer. Look at its pull request, then answer to try again."
		if c.landHeld(w) != "" {
			x.ask = ""
		}
	}
	return x
}
