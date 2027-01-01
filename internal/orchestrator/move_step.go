// The next-move step of a cycle (D4972): the one place that decides what happens
// to work that did not land. nextMove picks, this file acts, and the landing step
// leaves an item alone until the pick is `land`.

package orchestrator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// movesKey is the crossPhases key of a node whose failed items the next-move step
// has, so that a plan retries none of them.
const movesKey = "moves:"

// movesOn reports whether the next-move step decides for the bound node. A node
// that waits for `fugaro update` keeps its old deciders, alone.
func (c *cycle) movesOn() bool {
	return c.tick.Judge.Host != nil && c.tick.Land.Host != nil && c.state.SchemaVersion >= 10
}

// movesHave reports whether the bound node's item is this step's, so that the
// landing step waits for its pick.
func (c *cycle) movesHave(w WorkItem) bool {
	return c.movesOn() && c.notJudged(w) == "" && c.tick.Judge.memory().picks[sweepKey(c.state.AgentID, w)].Move.Name != runstore.MoveLand
}

// moves is one cycle's turn at every item of every node whose work did not land.
// It starts at most one run or judge, so that many stopped items, as after an
// update, are taken up one by one.
func (c *cycle) moves(ctx context.Context) error {
	if c.tick.Judge.Host == nil || c.tick.Land.Host == nil {
		return nil
	}
	before := c.planned
	for i := range c.nodes {
		c.bind(i)
		if c.movesOn() {
			for _, was := range slices.Clone(c.state.WorkItems) {
				if !c.fresh || c.planned > before {
					break
				}
				w, ok := c.state.Item(was.ID)
				if !ok {
					continue
				}
				if err := c.moveItem(ctx, w); err != nil {
					return err
				}
			}
		}
		c.settle()
	}
	c.bind(0)
	return nil
}

// moveItem picks the item's next move and carries it out. One that could not be
// carried out is picked again at the next read, from the facts of then.
func (c *cycle) moveItem(ctx context.Context, w WorkItem) error {
	if c.state.split(w) {
		return c.splitMerged(ctx, w)
	}
	got, err := c.nextMove(ctx, w)
	if err != nil {
		return err
	}
	m, mem := got.Move, c.tick.Judge.memory()
	if m.Name == "" || !mem.read[sweepKey(c.state.AgentID, w)].Equal(c.now) {
		return nil
	}
	done, why := false, ""
	switch m.Name {
	case runstore.MoveAskPerson:
		c.judgePerson(w, cmp.Or(got.Why, judgeAsks(got.Answer)))
		return nil
	case runstore.MoveLand:
		switch {
		case got.Answer.Move == "" && w.Phase == PhaseReview, got.Answer.Move != "" && w.Phase == PhaseReview && pickedToLand(c.state, w):
			return nil
		case got.Answer.Move == "":
			// Code's own `land` says only that the landing gates decide.
			review := PhaseReview
			if done, err = c.writeLanding(ctx, WorkItemOp{ID: w.ID, Phase: &review, Landing: &Landing{}}); !done {
				why = "its node could not be written"
			}
		default:
			done, why, err = c.landMove(ctx, w, m)
		}
	case runstore.MoveSplit:
		done, why, err = c.splitMove(ctx, w, m, got.Answer.Pieces, c.moveFacts)
	default:
		done, why, err = c.launchMove(ctx, w, m, c.moveFacts)
	}
	if err != nil || done {
		return err
	}
	if now, ok := c.state.Item(w.ID); ok && c.notJudged(now) == "" {
		n := judgeNote{landNote: landNote{reason: fmt.Sprintf("its next move is %s: %s", m.Name, why), held: c.heldBy(w.Repo, c.why[sweepKey(c.state.AgentID, w)])}}
		if why == moveNoRoom {
			n.held, n.asks = "a cap on running or started runs", true
		}
		c.judgeWaits(now, n)
	}
	return nil
}

// judgeAsks is the judge's own reason to ask a person, as its words and not ours.
func judgeAsks(a runstore.MoveAnswer) string {
	return fmt.Sprintf("The judge asks for a person: \"%s\"", safetext.Clip(strings.ReplaceAll(brief(a.Reason), `"`, "'"), 100))
}

// askWhy is why code settles on a person for the item, and what they can do.
func askWhy(f MoveFacts) string {
	then := "approve it again to start over"
	if f.PR > 0 {
		then = fmt.Sprintf("settle pull request %d by hand, or approve it again", f.PR)
	}
	why := "no move is left to try"
	switch {
	case f.RunsLeft != nil && *f.RunsLeft == 0:
		why = "its approval has no runs left"
	case f.CapReached != nil && *f.CapReached:
		why = "the budget is spent"
	case f.Conflict:
		why = "it conflicts with its base"
	case RunsAgain(f.Class):
		why = fmt.Sprintf("%s, %d runs in a row", f.Class, maxInfraRetries+1)
	case f.Ready && f.ChecksFail:
		why = "its checks fail again after a rework"
	case f.Ready && f.ReviewRefused:
		why = "its signed review refuses again after a rework"
	case f.Class != "":
		why = "its last run stopped (" + string(f.Class) + ")"
	}
	return fmt.Sprintf("No next move: %s. To go on, %s.", why, then)
}

// notOpen is for an item whose pull request somebody merged or closed.
func (c *cycle) notOpen(ctx context.Context, w WorkItem, now MoveFacts, state gitprov.PRState) (Judged, error) {
	if state != gitprov.PRMerged {
		return c.judgePerson(w, fmt.Sprintf("Pull request %d was closed without merging: approve it again to start over, or cancel it.", now.PR)), nil
	}
	if w.Phase == PhaseReview {
		// The merge read finishes it.
		delete(c.tick.Judge.memory().said, sweepKey(c.state.AgentID, w))
		return Judged{Why: "its pull request is merged"}, nil
	}
	return Judged{Why: "its pull request is merged"}, c.finishMerged(ctx, w.ID)
}

// splitMerged finishes a split task whose own pull request somebody merged by
// hand: its pieces would do that work again.
func (c *cycle) splitMerged(ctx context.Context, w WorkItem) error {
	key, mem := sweepKey(c.state.AgentID, w), c.tick.Judge.memory()
	if last, ok := mem.read[key]; ok && c.now.Before(last.Add(landHandedEvery)) || c.tick.Caps.notMine(w) != "" || landRun(c.state, w.ID).ID == "" {
		return nil
	}
	mem.read[key] = c.now
	f, now, err := c.stalledFacts(ctx, w)
	if err != nil || now.PR <= 0 || f.Land.Read.PR.State != gitprov.PRMerged {
		// An open one is the person's to close, and a failed read is tried again.
		if err != nil && !errors.As(err, new(*judgeNeedsPerson)) {
			c.note(w.ID, err)
		}
		return nil
	}
	if err := c.finishMerged(ctx, w.ID); err != nil {
		return err
	}
	if done, _ := c.state.Item(w.ID); done.Phase == PhaseDone {
		c.say(ctx, Notification{Kind: NotifyDecisionNeeded, Subject: w.ID,
			Text: fmt.Sprintf("%s is done: pull request %d was merged by hand, so its pieces were stopped. Close what they left open.", w.ID, now.PR)})
	}
	return nil
}

// toMoves hands an item the gates stopped back to the next-move step, where one
// of its moves answers what they found. It reports whether it did: a landing that
// was begun is called off, and a person is not asked.
func (c *cycle) toMoves(ctx context.Context, w WorkItem, it Intent, open bool, f LandFacts, verdict LandVerdict, why string) (bool, error) {
	if !c.movesOn() || !counted(w) || verdict != LandConflicted && !(verdict == LandNeedsPerson && (checksFail(f) || reviewRefused(f))) {
		return false, nil
	}
	if verdict != LandConflicted {
		if v, _ := landIsTheRuns(f, w); v != "" || landsOnJudge(f, w) {
			return false, nil
		}
	}
	free := w
	free.Landing = nil
	if !open && c.notJudged(free) != "" {
		return false, nil
	}
	key, mem := sweepKey(c.state.AgentID, w), c.tick.Judge.memory()
	delete(mem.read, key)
	delete(mem.picks, key)
	c.noteWait(w, landNote{reason: fmt.Sprintf("pull request %d: %s", f.Read.PR.Number, why)})
	if open {
		return true, c.callOffLanding(ctx, w, it, f, why)
	}
	if w.Landing != nil {
		_, err := c.writeLanding(ctx, WorkItemOp{ID: w.ID, Landing: &Landing{}})
		return true, err
	}
	return true, nil
}

func checksFail(f LandFacts) bool {
	return f.Read.Checks == gitprov.LandChecksFail && !f.Read.PR.Draft
}

// reviewRefused reports whether the signed review of this head does not ship.
func reviewRefused(f LandFacts) bool {
	r, pr := f.Review, f.Read.PR
	return r != nil && r.HeadSHA == pr.HeadSHA && r.Base == pr.Base && r.Verdict != runstore.VerdictShip
}

const (
	// maxFailedChecks and maxCheckOutput bound what a brief quotes of the checks:
	// maxCheckOutput is shared, and each gets minCheckOutput at least.
	maxFailedChecks = 10
	maxCheckOutput  = 3000
	minCheckOutput  = 1000
)

// landFailure is what the host's checks and the signed review say against the
// pull request, for the brief's untrusted part.
func landFailure(f LandFacts) string {
	clean := func(s string, limit int) string {
		var lines []string
		for line := range strings.Lines(s) {
			if line = strings.TrimSpace(safetext.Strip(line)); line != "" {
				lines = append(lines, line)
			}
		}
		// The end of a log says what failed.
		r := []rune(redact.Text(strings.Join(lines, "\n"), nil))
		return string(r[max(0, len(r)-limit):])
	}
	var out []string
	if reviewRefused(f) {
		out = append(out, "The separate signed review asks for changes:")
		for _, issue := range f.Review.Issues[:min(len(f.Review.Issues), maxFailedChecks)] {
			out = append(out, "- "+clean(issue, 300))
		}
	}
	for i, r := range f.Read.Failed {
		if i == maxFailedChecks {
			out = append(out, fmt.Sprintf("%d more checks fail.", len(f.Read.Failed)-i))
			break
		}
		name := safetext.Clip(redact.Text(safetext.OneLine(r.Name), nil), 120)
		out = append(out, fmt.Sprintf("The check %q failed.", cmp.Or(name, "with no name")))
		if said := clean(r.Output, max(minCheckOutput, maxCheckOutput/len(f.Read.Failed))); said != "" {
			out = append(out, said)
		}
	}
	return strings.Join(out, "\n")
}
