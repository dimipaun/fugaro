// The stalled-pull-request step: what one cycle does about an item whose pull
// request is stalled (SF4 of docs/stalled-pr-follow-up, D3620 to D3624).
//
// The decision is internal/stalled's and is pure. Everything a decision cannot
// be is here: the facts gathered from the runs' own records and the host's own
// paths, the follow-up the rule asks for, the landing it allows and the stop it
// names. Nothing in this file reads a store, a host or a clock of its own —
// every reading and every act is a seam (StalledSeams) — which is what lets a
// test drive a whole stalled pull request to a follow-up, a landing or a line
// with no run store, no provider and no repository.
//
// What the step reads is the five-state word's answer and never the runs alone
// (CLAUDE.md): the reader reports Read true only for a pull request that is
// stalled — no run going, no pause standing, not ready. The rule below is asked
// about a stalled pull request and about nothing else.

package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/stalled"
)

// StalledSeams is what one cycle follows a stalled pull request through: the
// reading its runs and its paths are gathered from, the launcher the follow-up
// is started by, and the lander the pull request is merged by. All three or
// none — a Tick built with fewer follows nothing up, lands nothing and records
// no stop, which is the direction a seam that was never wired fails in.
type StalledSeams struct {
	// Read gathers the pull request's runs and the one fact that belongs to the
	// pull request rather than to any of them (stalled.PR).
	Read StalledReader
	// Launch starts the follow-up: the item's next attempt, told which pull
	// request it pushes forward.
	Launch StalledLauncher
	// Land merges the pull request as it is, with its leftovers filed as
	// follow-ups (stalled.Land, D3624).
	Land StalledLander
}

// Set reports whether every seam the step acts through is there.
func (s StalledSeams) Set() bool { return s.Read != nil && s.Launch != nil && s.Land != nil }

// StalledReading is what the step is told about one item from outside this
// package: the pull request's number, its runs oldest first, and whether its own
// changed paths are a security path.
//
// Read false is a reading that could not be made, and it is not the zero
// reading of an item with nothing to say: nothing is decided on a reading that
// was not made (the ladder's own G5), and it is also the answer for an item
// whose pull request is not stalled at all — one a run is going on, one the
// orchestrator will resume, one that is ready. A reader that reported such an
// item would have the step act on a pull request the daemon is already working,
// which is the one thing the five-state word is read for.
type StalledReading struct {
	// Read is whether the reading was made and the pull request is stalled.
	Read bool
	// PRNumber is the pull request's number, and it is what a follow-up is told
	// to push forward and what a landing merges.
	PRNumber int
	// Head is the head the pull request is at as the reading made it. It is
	// what a landing is bound to: the rule's landing is decided on the run that
	// left this commit verified and shipped, and a merge that named no head
	// would land whatever the pull request had moved to since (D1243, D1245).
	// The lander refuses a head it cannot bind to, and that refusal is a stop
	// rather than a merge nobody read.
	Head string
	// Runs are the pull request's runs, oldest first, as its records state them.
	// A review run belongs here too and is not an attempt (stalled.Run).
	Runs []stalled.Run
	// SecurityPath is whether the pull request's own changed paths are a
	// security path, over the whole diff (stalled.PR).
	SecurityPath bool
}

// StalledReader gathers the reading for one item. An error is a read that did
// not happen: it ends that item's turn, is carried as the cycle's own warning
// (Report.StalledErr) and never ends the cycle, and the item is read again next
// cycle. An item whose runs cannot be read at all is a reading with Read false,
// which the step leaves alone.
type StalledReader interface {
	StalledFacts(ctx context.Context, item WorkItem) (StalledReading, error)
}

// StalledRequest is one follow-up: the item, the run id the cycle has already
// minted and committed for it, and the pull request the run is told to push
// forward — its `--pr`.
//
// The number travels here and not in a Spec because it belongs to no person's
// approval: a Spec is the declarative half of an item, the half an approval
// binds, and which pull request a follow-up continues is the daemon's own
// reading of the runs.
type StalledRequest struct {
	Item     WorkItem
	RunID    string
	PRNumber int
}

// StalledLauncher starts one follow-up under the run id the request carries and
// no other. An error ends the cycle with the item exactly where the intent left
// it: the intent is committed before the launch (Starter), so the cycle after
// this one re-issues the same run rather than minting a second one (D1231).
type StalledLauncher interface {
	LaunchStalled(ctx context.Context, req StalledRequest) error
}

// StalledLander merges the pull request as it is, bound to the head the rule
// judged (StalledReading.Head): a push since the reading refuses the merge
// rather than landing a commit nobody read (D1243, D1245). The item needs no
// record of its own here: the merge read is what moves an item whose pull
// request merged to done (D2705), and a landing is a merge like any other.
//
// A refusal — the head moved, the host holds no merge credential, the pull
// request is no longer open — is a stop with a question, never a cycle that
// fails: the host would not act, and a person is who can (mergeRefusalCode
// names the refusals). An outage that is not one is a warning, and the next
// cycle tries it again.
type StalledLander interface {
	LandStalled(ctx context.Context, item WorkItem, prNumber int, head string) error
}

// stalled is one cycle's turn at the stalled pull requests of the node it is
// bound to: every item of that node, decided by the rule and acted on.
//
// The three questions Plan asks before it launches anything are asked here too —
// a follow-up is a launch and a landing is a merge, so a cycle that spends
// nothing while the budget switch holds starts nothing while it holds either —
// and so is the daemon's pause, over the whole project, for the reason the
// resume reads it: a cycle that is stopped acts on nothing, whatever stopped it.
func (c *cycle) stalled(ctx context.Context) error {
	if !c.tick.Stalled.Set() || !c.fresh || c.movesOn() {
		return nil
	}
	if c.tick.Caps.KillSwitch || OverCap(c.state) || BreakerOpen(c.state, c.now) || c.paused {
		return nil
	}
	// The step runs before carry, so the map an item another orchestrator holds
	// is remembered in may not exist yet: carry makes it on first use, and this
	// is one.
	if c.held == nil {
		c.held = map[string]bool{}
	}
	for _, w := range c.state.WorkItems {
		if err := c.stalledItem(ctx, w.ID); err != nil {
			return err
		}
	}
	return nil
}

// stalledItem decides one item and acts on the answer. The item is looked up
// again rather than carried in from the caller, because every act this cycle
// makes is a write and a write replaces the node the item came from.
//
// Five items are left alone before the rule is asked, and none of them is
// this step's to move: an item with an attempt that has not reported, whose
// recovery is the loop's; an item the ladder is carrying, whose rung is the
// ladder's decision; an item whose stop is already recorded, whose question is
// a person's; an item nothing of ours has ever run for, which has no pull
// request to read; and an item whose pull request is not stalled, which the
// reader itself reports as Read false.
func (c *cycle) stalledItem(ctx context.Context, id string) error {
	w, ok := c.state.Item(id)
	if !ok || w.Phase.Done() || c.tick.Caps.notMine(w) != "" {
		return nil
	}
	if _, open := openIntentOf(c.state, w.ID); open {
		// An attempt of the item's has not reported. What the loop does with it is
		// the loop's — its recovery, its retry, its abandonment — and a follow-up
		// beside it would be a second run of work already going.
		return nil
	}
	if w.Escalation != nil {
		// The ladder is carrying the item: a rung it has entered is the rung that
		// answers for it, and a follow-up started beside the ledger would move the
		// head a rung 0 rebase or a rung 2 pass is working on.
		return nil
	}
	if stalledAsked(c.state, w) {
		// The stop stands and the question is on the node: the line the write
		// left is the answer until a person acts on it, and reading the pull
		// request again every cycle answers nothing they have not already been
		// told. The question's resolution is the person's, and a resolved
		// question is off the node, which is what puts the item back in reach.
		return nil
	}
	if attemptsCommitted(c.state, w.ID) == 0 {
		// Nothing of ours has run for the item: a launch is what puts a pull
		// request of ours on it, so there is none to read and none to follow
		// up (stalled.Run). Reading it would be a host call per never-launched
		// item per cycle for an answer the rule has no run to give.
		return nil
	}
	read, err := c.tick.Stalled.Read.StalledFacts(ctx, w)
	if err != nil {
		// A read that did not happen is this item's turn over, and never the
		// cycle's: the items beside it and the plan and nodes after it are
		// other work, and one pull request nobody could read must not hold the
		// whole cadence back. The item is read again next cycle.
		c.rep.StalledErr = errors.Join(c.rep.StalledErr, err)
		return nil
	}
	if !read.Read || read.PRNumber <= 0 {
		return nil
	}
	open, unbumped := upstreamHolds(c.state, w)
	switch d := stalled.Decide(stalled.PR{Runs: read.Runs, SecurityPath: read.SecurityPath, UpstreamOpen: open, Unbumped: unbumped}); d.Kind {
	case stalled.Launch:
		return c.stalledFollowUp(ctx, w, read)
	case stalled.Land:
		return c.stalledLand(ctx, w, read)
	default:
		if d.Reason == stalled.ReasonUpstream {
			// Only waiting: nothing is recorded and a later tick looks again. The
			// item is held so this cycle's plan and ladder start no run for it.
			key := claimKey(c.state.AgentID, w)
			c.held[key] = true
			if c.waiting == nil {
				c.waiting = map[string]bool{}
			}
			c.waiting[key] = true
			c.rep.Waited++
			return nil
		}
		return c.stalledStop(ctx, w, stalledStopNote(d, read), stalledStopQuestion(w, d, read.Runs))
	}
}

// stalledAsked reports whether the step's stop on w already stands: under the
// item's own id, or under an attempt's where a later bump left a draft.
func stalledAsked(s State, w WorkItem) bool {
	_, asked := s.Decision(stalledQuestionID(w.ID))
	for n := 1; !asked && n <= w.Attempts; n++ {
		_, asked = s.Decision(stalledQuestionID(w.ID + "-" + strconv.Itoa(n)))
	}
	return asked
}

// stalledOpen reports whether the stop still waits for its answer. An answer, or
// an approval after it, lets the next-move step go on.
func stalledOpen(s State, w WorkItem) bool {
	at, _ := ladderCoveredAt(w)
	return slices.ContainsFunc(s.Decisions, func(d Decision) bool {
		return !d.Resolved() && !at.After(d.At) && (d.ID == stalledQuestionID(w.ID) ||
			slices.ContainsFunc(s.Intents, func(it Intent) bool {
				return IntentItem(it.ID) == w.ID && d.ID == stalledQuestionID(w.ID+"-"+strconv.Itoa(IntentAttempt(it.ID)))
			}))
	})
}

// upstreamHolds is what holds w's landing, read off the node alone and never
// off w's own record (R8): its publications_from upstreams not done, and those
// done while w is not bumped. An upstream the node does not carry is open.
func upstreamHolds(s State, w WorkItem) (open, unbumped []string) {
	for _, entry := range w.PublicationsFrom {
		id, name, _ := strings.Cut(entry, ":")
		up, ok := s.Item(id)
		done := ok && up.Phase == PhaseDone
		if done && w.Bump != nil && w.Bump.Bumped {
			continue
		}
		ref := id
		if ok {
			ref = up.Repo
		}
		// The upstream's number is what an attempt of w's was launched with.
		for _, it := range s.Intents {
			for _, in := range it.PublicationInputs {
				if IntentItem(it.ID) == w.ID && in.Name == name && in.PR > 0 {
					ref = in.Repo + "#" + strconv.Itoa(in.PR)
				}
			}
		}
		if done {
			unbumped = append(unbumped, ref)
		} else {
			open = append(open, ref)
		}
	}
	return open, unbumped
}

// stalledFollowUp starts the follow-up the rule asked for: the item's next
// attempt, carried out by the ordinary intent-first machinery, except that the
// run is told which pull request it continues.
//
// It is the plan's own action the step carries out (nextAttempt), and that is
// deliberate twice over: the approval, the digest and the attempt are read by
// the one function that reads them everywhere, and the intent the starter
// commits is what spends the item's allowance — so the plan this cycle makes
// after the step finds no attempt to start and does not follow the same pull
// request up twice, once with its number and once without.
func (c *cycle) stalledFollowUp(ctx context.Context, w WorkItem, read StalledReading) error {
	a, ok := nextAttempt(c.state, c.cross, w)
	if !ok {
		if w.Phase == PhaseReview {
			// The rule asked for a follow-up and the item waits in review,
			// where no attempt starts from (startable): the runs say the pull
			// request has something left to try, and the phase says the item is
			// waiting on a merge of that same pull request. Neither moves on its
			// own — a draft never merges — so the stop is recorded and the
			// person is told, rather than the step doing nothing about it every
			// cycle (F69's "must say so, not stop silently").
			return c.stalledStop(ctx, w, stalledNoStartNote(read), stalledNoStartQuestion(w))
		}
		// The loop holds nothing for the item either — no standing approval, an
		// item a run is moving through, a dependency still open — so the
		// follow-up is not this cycle's to start. Nothing is recorded: the rule
		// answers about the pull request's runs, and a launch no write would
		// allow is not one to ask a person about.
		return nil
	}
	if !c.counts.Room(c.tick.Caps, c.planned) {
		return nil
	}
	starter := Starter{
		Launcher:   stalledLaunch{seam: c.tick.Stalled.Launch, item: w, pr: read.PRNumber},
		Commit:     c.commit,
		Mint:       c.tick.Mint,
		Claims:     c.tick.Claims,
		Upstream:   c.tick.Upstream,
		ClearSince: c.tick.ClearSince,
		unpinned:   true,
	}
	next, err := starter.Start(ctx, c.state, a, c.now)
	if errors.Is(err, ErrItemClaimed) {
		// Another orchestrator holds the item: the same skip the plan's own
		// actions take (carry), counted the same way and spending no room.
		c.note(w.ID, err)
		c.held[claimKey(c.state.AgentID, w)] = true
		return c.skipClaimed(ctx, w.ID, err)
	}
	if err != nil {
		return err
	}
	c.state = next
	c.planned++
	c.rep.Stalled++
	return nil
}

// stalledLaunch is the Launcher a follow-up is started through: the ordinary
// intent-first machinery (claim, mint, commit, start), with the one thing that
// is not ordinary — the run is asked to push a named pull request forward, which
// the item's own spec cannot carry.
type stalledLaunch struct {
	seam StalledLauncher
	item WorkItem
	pr   int
}

func (l stalledLaunch) Launch(ctx context.Context, spec Spec, runID string) (string, error) {
	if err := l.seam.LaunchStalled(ctx, StalledRequest{Item: l.item, RunID: runID, PRNumber: l.pr}); err != nil {
		return "", err
	}
	return runID, nil
}

// stalledLand merges the pull request the rule said may be merged, at the head
// the rule judged and no other. Nothing is written on the node: the merge read
// is what moves an item whose pull request merged to done, and a landing that
// already happened reads as any other merge the cycle after this one.
//
// A refusal and an outage are told apart, the way a rung 3 landing already
// tells them (mergeRefusalCode): a host that would not take the merge is a stop
// with a question, because no cycle changes what the host answered and the item
// must not poll it every cycle; a host that did not answer is a warning, and
// the next cycle tries again.
//
// A held item is not merged: the hold is the pause a person or a session puts
// on the item (HoldFactKey), and a merge is the one act of the daemon's on it
// that cannot be taken back. The pull request is left where it is, and the
// cycle that follows the release finds the same reading and lands it then.
func (c *cycle) stalledLand(ctx context.Context, w WorkItem, read StalledReading) error {
	if c.state.Holds(w.ID) || w.SplitFrom != "" {
		// Only the landing step knows what a piece may touch.
		return nil
	}
	err := c.tick.Stalled.Land.LandStalled(ctx, w, read.PRNumber, read.Head)
	if err == nil {
		c.rep.Stalled++
		return nil
	}
	if code := mergeRefusalCode(err); code != "" {
		return c.stalledStop(ctx, w, stalledLandRefusedNote(read, code), stalledLandRefusedQuestion(w, code))
	}
	c.rep.StalledErr = errors.Join(c.rep.StalledErr, err)
	return nil
}

// stalledStop records the stop, once per item: the note the item carries and
// the question a person is asked. The note is the item's own — what the
// document carries about a stopped pull request, in closed codes a reader
// outside the daemon can read (SF5) — and the question beside it is the same
// stop as a sentence, which is the whole of what a stop does (stalled.Stop).
//
// The approval goes with the stop wherever a plan could still start from the
// item (startable), which is what makes the stop the whole answer rather than a
// line beside the launch it exists to prevent (D3623): with nothing to approve
// an attempt, the plan finds no action and starts nothing. An item in `review`
// keeps its approval — no plan starts from there anyway — so a person is not
// put further from the attempt the item still owes.
//
// One question per item and not one per stop: the answer a person gives is what
// has to change before another run could end otherwise, and the line is what
// says so until they do. A cycle that re-read the same stopped pull request
// therefore asks nothing more, and neither does one after the person's read of
// it — the question is on the node and the resolution is theirs.
func (c *cycle) stalledStop(ctx context.Context, w WorkItem, note, question string) error {
	id := stalledQuestionID(w.ID)
	if _, ok := c.state.Decision(id); ok {
		return nil
	}
	op := WorkItemOp{ID: w.ID, Note: &note}
	if startable(w.Phase) {
		// The item is one a plan could still start from, so the approval goes
		// with the stop: `nextAttempt` starts nothing without one, and a stop
		// that left it standing would have the plan launch in this same cycle
		// the follow-up the stop exists to prevent (D3623). An item whose phase
		// a launch cannot start from — `review` — is left its approval: there
		// is nothing to prevent, and taking it off would only put the item
		// beyond a person's next attempt.
		clear := true
		op.ClearApproval = &clear
	}
	ops := []Op{
		{Op: OpWorkItemUpsert, WorkItem: &op},
		{Op: OpDecisionAdd, Decision: &DecisionOp{ID: id, Question: question, WaitingOn: OnPerson}},
	}
	// The stop is a write like the fold's: a node whose size fence refuses it is
	// compacted and the ops applied once more (applyOrCompact), and a node that
	// still will not take them is named (Overflow) and left for the next cycle —
	// nothing is said and nothing is counted for a stop that did not land, and
	// one write that cannot land must not end the cycle (requirement 3).
	next, ok, err := c.applyOrCompact(ctx, c.state, Patch{BaseRev: c.state.Rev, Ops: ops}, Actor{Class: Daemon, Now: c.now})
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
	c.rep.Stalled++
	return nil
}

// stalledStopNote is the one line a stopped pull request leaves on its item, in
// closed codes: which pull request, why the rule stopped it, the failure class
// of each attempt the records carry, and the setting a person changes. It is
// what a reader that may read the node and nothing beside it answers a stopped
// item with (SF5), and it is what error messages never are: codes and names, no
// path, no prompt, no sentence from an agent.
func stalledStopNote(d stalled.Decision, read StalledReading) string {
	line := "stopped: pull request " + strconv.Itoa(read.PRNumber) + " is stalled and will not be tried again; " + string(d.Reason)
	if classes := stalledRunClasses(read.Runs); classes != "" {
		line += "; attempts failed " + classes
	}
	if d.Setting != "" {
		line += "; change " + string(d.Setting)
	}
	return line
}

// stalledStopQuestion is the same stop as the question a person is asked: a
// sentence rather than a line of codes, because it is read by a person and not
// by a reader. Both carry the class of each attempt and the setting, which is
// what makes the class of a repeated failure actionable rather than only true.
func stalledStopQuestion(w WorkItem, d stalled.Decision, runs []stalled.Run) string {
	line := "The pull request of " + w.ID + " is stalled and will not be tried again: " + stalledStopReason(d.Reason) + "."
	if classes := stalledRunClasses(runs); classes != "" {
		line += " Its attempts failed " + classes + "."
	}
	if d.Setting != "" {
		line += " Change " + string(d.Setting) + " before it is tried again."
	}
	return line
}

// stalledStopReason is the rule's reason as a person reads it.
func stalledStopReason(r stalled.Reason) string {
	switch r {
	case stalled.ReasonNeedsAPerson:
		return "the last attempt needs a person before another run can end any differently"
	case stalled.ReasonSameClass:
		return "the same failure happened twice, so a third pass would repeat it"
	case stalled.ReasonAttemptsSpent:
		return "its attempts are spent"
	case stalled.ReasonSecurityPath:
		return "it is a security path, and only a person may land one"
	case stalled.ReasonKeptDraft:
		return "kept a draft on request (`--draft`); a person decides"
	default:
		return "no run of ours is on it"
	}
}

// stalledNoStartNote is the stop a follow-up cannot start from: the rule says
// the pull request's runs still have something to try, and the item waits in
// `review`, where no attempt starts from (startable). It is a stop and not a
// silence because nothing about the item moves on its own — a draft pull
// request never merges — so a person is who the item waits on (F69).
func stalledNoStartNote(read StalledReading) string {
	return "stopped: pull request " + strconv.Itoa(read.PRNumber) +
		" is stalled and will not be tried again; the follow-up cannot start while the item is in review"
}

// stalledNoStartQuestion is that stop as the question a person is asked.
func stalledNoStartQuestion(w WorkItem) string {
	return "The pull request of " + w.ID + " is stalled and its runs still have something to try, " +
		"but the item waits in review, where no follow-up starts. Read it and decide what happens to it."
}

// stalledLandRefusedNote is the stop a host's own refusal of the merge leaves:
// the code is mergeRefusalCode's, a closed word and never the host's sentence,
// so the note stays codes a reader may show (SF5).
func stalledLandRefusedNote(read StalledReading, code string) string {
	return "stopped: pull request " + strconv.Itoa(read.PRNumber) +
		" is stalled and will not be tried again; the host would not take the merge (" + code + ")"
}

// stalledLandRefusedQuestion is that refusal as the question a person is asked.
func stalledLandRefusedQuestion(w WorkItem, code string) string {
	return "The host would not merge the pull request of " + w.ID + " (" + code +
		"), so it is still open. Read it and decide what happens to it."
}

// stalledRunClasses is the failure class of each of the pull request's attempts,
// oldest first, as the records write them (SF1). A run that is no attempt
// (stalled.Run.Attempt) and a run that names no class are left
// out: what this answers is the class the rule read, not a placeholder for one
// it did not.
func stalledRunClasses(runs []stalled.Run) string {
	var parts []string
	for _, r := range runs {
		if !r.Attempt() || r.Class == "" {
			continue
		}
		parts = append(parts, string(r.Class))
	}
	return strings.Join(parts, ", ")
}

// stalledQuestionID is the name the step's question about one item is written
// under: the item's own id with the step's suffix, and the id cut to fit with a
// digest of the whole of it behind where the two do not, exactly as the ladder
// derives its own (ladderQuestionID). The suffix is what keeps the two apart —
// an item may be both stalled and ladder-carried — and the digest is taken over
// the suffix with the id, so an id too long to carry it lands on a name the
// ladder's over the same id does not: two questions about one item are two
// names, whether or not the id fits.
func stalledQuestionID(itemID string) string {
	const suffix = "-stalled"
	if len(itemID)+len(suffix) <= maxNameRunes {
		return itemID + suffix
	}
	sum := sha256.Sum256([]byte(itemID + suffix))
	tail := "-" + hex.EncodeToString(sum[:])[:questionHashHex]
	return itemID[:min(len(itemID), maxNameRunes-len(tail))] + tail
}
