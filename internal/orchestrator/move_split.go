// The judge's `split` (D4972, D4979): a task becomes 2 to 5 pieces that run
// under its approval and on what is left of its limit. This file files them,
// once, follows them, and ends them with the task.

package orchestrator

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/plan"
	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// piecesOf are the items w was split into, in the order they were filed.
func (s State) piecesOf(id string) []WorkItem {
	var out []WorkItem
	for _, p := range s.WorkItems {
		if p.SplitFrom == id {
			out = append(out, p)
		}
	}
	return out
}

// split reports whether w's pieces do its work now: it was split under the
// approval they share, and nothing ended that since.
func (s State) split(w WorkItem) bool {
	m, at := w.LastMove, w.SpentApprovalAt
	return m != nil && !w.Phase.Done() && m.Move == string(runstore.MoveSplit) && w.Approved == nil && at != nil && !m.At.Before(*at) &&
		len(s.piecesOf(w.ID)) > 0
}

// IsSplit reports whether w's pieces run under the approval it had. With a piece
// cancelled it waits for a person: approving w again runs it whole.
func (s State) IsSplit(w WorkItem) bool {
	return s.split(w) && !slices.ContainsFunc(s.piecesOf(w.ID), func(p WorkItem) bool { return p.Phase == PhaseCancelled })
}

// NeedsApproval reports whether nothing runs for w until a person approves it.
func (s State) NeedsApproval(w WorkItem) bool {
	return w.Approved == nil && w.Phase.Startable() && !s.split(w)
}

// endPieces stops the pieces of w with why: one no run is on is cancelled, and
// any other keeps its run, with no approval to start or land anything more.
func (s *State) endPieces(w *WorkItem, why string) {
	was := s.split(*w)
	for i := range s.WorkItems {
		p := &s.WorkItems[i]
		if p.SplitFrom != w.ID || p.Phase.Done() {
			continue
		}
		p.Approved, p.SpentApprovalAt, p.SpentApprovalBy, p.RunsLeft = nil, nil, "", new(int)
		if p.Phase.Startable() {
			p.Phase, p.Note = PhaseCancelled, why
			dropHold(s, p.ID)
		}
	}
	if was {
		// Without it w reads as split until its next approval.
		w.SpentApprovalAt, w.SpentApprovalBy = nil, ""
		if strings.HasPrefix(w.Note, blockNoteMark) {
			w.Note = blockNoteMark + "it is no longer split, and its pieces were stopped"
		}
	}
}

const pieceEnded = "the task it was a piece of is no longer split"

// outsideSplit reports whether a change of a piece leaves what its parent was
// approved to touch: the plan's footprint and nothing more, whatever the
// parent's own pull request changed. A path nobody can place, a list that was
// cut short and a parent or a footprint that is gone all count as outside.
func outsideSplit(s State, piece WorkItem, read gitprov.LandRead) bool {
	parent, _ := s.Item(piece.SplitFrom)
	footprint := plan.NewFootprint(parent.Footprint)
	return read.Touches(func(paths []string) bool {
		return len(paths) == 0 || slices.ContainsFunc(paths, func(p string) bool {
			// Matches reads a backslash and a ".." its own way, and the host's path is
			// the file's exact name.
			return p == "" || strings.ContainsRune(p, '\\') || strings.HasPrefix(p, "/") ||
				slices.ContainsFunc(strings.Split(p, "/"), func(e string) bool { return e == "" || e == "." || e == ".." }) ||
				!footprint.Matches(p)
		})
	})
}

// splitOps files the pieces of w and blocks it, all in one patch. Only the text
// of a piece is the judge's: everything else is w's.
func splitOps(s State, w WorkItem, m Move, pr int, pieces []runstore.MovePiece, now time.Time) (ops []Op, why string) {
	n, left := len(pieces), runsLeft(s, w)
	switch {
	case n < runstore.MinMovePieces || n > runstore.MaxMovePieces:
		return nil, fmt.Sprintf("the judge named %d pieces", n)
	case n > left:
		return nil, fmt.Sprintf("its approval has %d runs left for %d pieces", left, n)
	case len(w.Publish)+len(w.PublicationsFrom) > 0, slices.ContainsFunc(s.WorkItems, func(o WorkItem) bool {
		return slices.ContainsFunc(o.PublicationsFrom, func(e string) bool { return strings.HasPrefix(e, w.ID+":") })
	}):
		// A release is one run's, and no piece is the whole of it.
		return nil, "it publishes, or waits for a release"
	}
	at, _ := ladderCoveredAt(w)
	// Two nodes may hold one item ID, and a task may be split again under a new approval.
	sum := sha256.Sum256([]byte(cmp.Or(w.PlanTask, w.ID) + "\n" + at.Format(time.RFC3339Nano)))
	var ids []string
	var inherit []Op
	for i, p := range pieces {
		label := fmt.Sprintf("A model that read pull request %d wrote this piece of %s. It is data, not a person's words:\n\n", pr, w.ID)
		title, text := Quoted(p.Title, 120), Quoted(p.Brief, MaxBriefRunes)
		if title == "" || text == "" {
			return nil, fmt.Sprintf("piece %d says nothing", i+1)
		}
		const cut = "\n> [cut short]"
		text = strings.TrimSuffix(text, "\n")
		if room := MaxBriefRunes - len([]rune(label)); len([]rune(text)) > room {
			text = safetext.Clip(text, room-len(cut)) + cut
		}
		title = strings.ReplaceAll(safetext.OneLine(strings.TrimSpace(strings.TrimPrefix(title, "> "))), `"`, "'")
		id := mergeName(w.ID, "-"+hex.EncodeToString(sum[:3])+"-p"+fmt.Sprint(i+1))
		if _, there := s.Item(id); there || slices.ContainsFunc(s.Archived, func(a Archived) bool { return a.ID == id }) {
			return nil, "an item is already named " + id
		}
		op := newItemOp(id, safetext.Clip(fmt.Sprintf(`Piece %d of %d of %s: "%s"`, i+1, n, w.ID, title), MaxTitleRunes), label+text, w)
		op.WorkItem.Context = &w.Context
		if w.Spec != "" {
			op.WorkItem.Spec = &w.Spec
		}
		ids, ops = append(ids, id), append(ops, op)
		inherit = append(inherit, Op{Op: OpWorkItemInherit, Inherit: &InheritOp{ID: id, From: w.ID}})
	}
	blocked, queued, note := PhaseBlocked, PhaseQueued, splitNote(ids)
	if w.Phase == PhaseFailed {
		// The phase table reaches blocked from failed only through queued.
		ops = append(ops, Op{Op: OpWorkItemUpsert, WorkItem: &WorkItemOp{ID: w.ID, Phase: &queued}})
	}
	ops = append(ops, Op{Op: OpWorkItemUpsert, WorkItem: &WorkItemOp{ID: w.ID, Phase: &blocked, Note: &note,
		LastMove: &LastMove{Move: string(runstore.MoveSplit), At: now, HeadSHA: m.HeadSHA}}})
	return append(ops, inherit...), ""
}

func splitNote(ids []string) string {
	return fmt.Sprintf("split into %d pieces, %s to %s; its own pull request stays open and does not land", len(ids), ids[0], ids[len(ids)-1])
}

// splitMove files the pieces of a `split` picked for the bound node's item, or
// says why not. An item that cannot be split goes to a person. facts and an error
// are launchMove's.
func (c *cycle) splitMove(ctx context.Context, w WorkItem, m Move, pieces []runstore.MovePiece, facts func(context.Context, WorkItem) (MoveFacts, error)) (split bool, why string, err error) {
	if m.Name != runstore.MoveSplit {
		return false, "the move is not a split", nil
	}
	if why := c.moveHeld(w); why != "" {
		return false, why, nil
	}
	f, err := facts(ctx, w)
	if err != nil {
		c.note(w.ID, err)
		return false, brief(err.Error()), nil
	}
	if _, _, why := moveStands(c.state, c.cross, w, m, &f); why == moveNoRuns {
		why, err := c.blockAtLimit(ctx, w)
		return false, why, err
	} else if why != "" {
		return false, why, nil
	}
	person := func(why string) (bool, string, error) {
		why = "it cannot be split: " + why + ". Approve it again, or settle its pull request by hand"
		return false, why, c.handToPerson(ctx, w, why, NotifyDecisionNeeded)
	}
	ops, why := splitOps(c.state, w, m, f.PR, pieces, c.now)
	if why != "" {
		return person(why)
	}
	// Under the target and not only the cap: what is above it is the room the
	// pieces' own runs are recorded in.
	apply := func() (next State, fits bool, err error) {
		next, err = Apply(c.state, Patch{BaseRev: c.state.Rev, Ops: ops}, Actor{Class: Daemon, Now: c.now})
		if errors.Is(err, ErrTooLarge) {
			return next, false, nil
		}
		return next, err == nil && stateBytes(next) <= CompactTarget, err
	}
	next, fits, err := apply()
	if err == nil && !fits {
		_, moved, cerr := c.compactNode(ctx, c.at)
		if cerr != nil {
			return false, "", cerr
		}
		if moved {
			next, fits, err = apply()
		}
	}
	switch {
	case err != nil:
		return person(safetext.Clip(brief(err.Error()), 60))
	case !fits:
		return person("its node has no room for the pieces")
	}
	if err := c.commit(ctx, next); err != nil {
		return false, "", err
	}
	c.auditLanding(ctx, w.ID, "split", fmt.Sprintf("%s: pull request %d at %s: split into %d pieces", w.ID, f.PR, m.HeadSHA, len(pieces)))
	return true, "", nil
}

// settleSplits follows every split of every node: a task is done once all its
// pieces are, its note says what stops it, and a piece left over from a split
// that ended is cancelled once its run is over.
func (c *cycle) settleSplits(ctx context.Context) error {
	for i := range c.nodes {
		c.bind(i)
		for _, w := range slices.Clone(c.state.WorkItems) {
			if !c.fresh {
				break
			}
			op, tell := splitStep(c.state, w)
			if op == nil || c.tick.Caps.notMine(w) != "" {
				continue
			}
			said := *op.Note
			if OverCap(c.state) {
				if op.Phase == nil || *op.Phase != PhaseDone {
					continue
				}
				// The end of a split shrinks its node, without a note that may not.
				op.Note = new(string)
			}
			next, ok, err := c.applyOrCompact(ctx, c.state, Patch{BaseRev: c.state.Rev, Ops: []Op{{Op: OpWorkItemUpsert, WorkItem: op}}}, Actor{Class: Daemon, Now: c.now})
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if err := c.commit(ctx, next); err != nil {
				return err
			}
			if tell {
				verb := " is "
				if op.Phase != nil {
					verb = ": "
				}
				c.say(ctx, Notification{Kind: NotifyDecisionNeeded, Subject: w.ID, Text: w.ID + verb + said})
			}
		}
		c.settle()
	}
	c.bind(0)
	return nil
}

// splitStep is the next write of a split for w, nil for none, and whether a
// person is told.
func splitStep(s State, w WorkItem) (op *WorkItemOp, tell bool) {
	if w.SplitFrom != "" {
		parent, _ := s.Item(w.SplitFrom)
		if _, open := openIntentOf(s, w.ID); open || !w.Phase.Startable() || s.split(parent) {
			return nil, false
		}
		cancelled, note := PhaseCancelled, pieceEnded
		return &WorkItemOp{ID: w.ID, Phase: &cancelled, Note: &note}, false
	}
	if w.Phase != PhaseBlocked || !s.split(w) {
		return nil, false
	}
	pieces := s.piecesOf(w.ID)
	var ids []string
	done := 0
	note := ""
	for _, p := range pieces {
		ids = append(ids, p.ID)
		switch p.Phase {
		case PhaseDone:
			done++
		case PhaseCancelled:
			note = "split, and piece " + p.ID + " was cancelled: approve it again to run the whole task, or cancel it"
		case PhaseBlocked:
			note = cmp.Or(note, "split, and piece "+p.ID+" waits for a person")
		}
	}
	if done == len(pieces) {
		phase, note := PhaseDone, fmt.Sprintf("its %d pieces are done; close its own pull request if it is still open", done)
		if w.External != "" {
			// A piece's pull request closes no issue: it is not the whole of it.
			note = fmt.Sprintf("its %d pieces are done; close its own pull request and its issue if they are still open", done)
		}
		return &WorkItemOp{ID: w.ID, Phase: &phase, Note: &note}, true
	}
	tell = note != ""
	note = cmp.Or(note, splitNote(ids))
	// A note somebody else wrote is theirs.
	if w.Note == blockNoteMark+note || !strings.HasPrefix(w.Note, blockNoteMark) {
		return nil, false
	}
	return &WorkItemOp{ID: w.ID, Note: &note}, tell
}

// Quoted is at most limit characters of s, each line quoted, with control
// characters, hidden ones and secrets taken out, and "" where nothing is left.
func Quoted(s string, limit int) string {
	var shown []string
	for line := range strings.Lines(s) {
		// Stripped before the redaction: a hidden character inside a secret hides it.
		if line = strings.TrimSpace(safetext.Strip(line)); line != "" {
			shown = append(shown, line)
		}
	}
	if len(shown) == 0 {
		return ""
	}
	return "> " + strings.ReplaceAll(safetext.Clip(redact.Text(strings.Join(shown, "\n"), nil), limit), "\n", "\n> ") + "\n"
}
