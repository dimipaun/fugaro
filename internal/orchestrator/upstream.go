package orchestrator

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/runstore"
)

// UpstreamRead is upstreamRecord: the newest ready, succeeded run record of
// repo on the pull request the runs of one item opened or followed, else the
// running one of the item's newest run, and nil where there is none (F21, R7 of
// docs/early-publish). Read it through usableIn. It warns of its own errors.
type UpstreamRead func(ctx context.Context, repo string, runIDs []string) (*runstore.Record, error)

// upstreamWait prefixes the crossPhases key of an item whose upstream is at
// review or done but has nothing to build on yet. No reference holds a colon.
const upstreamWait = "upstream:"

// upstreamEarly prefixes the crossPhases key of one item and one running
// upstream whose record already shows every publication the item takes from it.
const upstreamEarly = "early:"

func earlyKey(itemID, upstreamID string) string { return upstreamEarly + itemID + ":" + upstreamID }

// usableIn is rec as an upstream in phase may be built on: a running one with a
// pull request while the item runs, a ready one after, and otherwise none.
func usableIn(phase Phase, rec *runstore.Record) *runstore.Record {
	if rec == nil || (rec.Status == runstore.StatusRunning) != (phase == PhaseRunning) {
		return nil
	}
	if phase == PhaseRunning && (rec.PR == nil || rec.PR.Number <= 0) {
		return nil
	}
	return rec
}

const upstreamTransition = "-upstream"

// upstreamAnswer is one upstream's read, a failed one kept so it is not repeated.
type upstreamAnswer struct {
	rec *runstore.Record
	err error
}

// runIDsOf is every run id the state records for one item.
func runIDsOf(s State, w WorkItem) []string {
	var ids []string
	for _, it := range s.Intents {
		if IntentItem(it.ID) == w.ID {
			ids = append(ids, it.RunID)
		}
	}
	if w.RunID != "" && !slices.Contains(ids, w.RunID) {
		ids = append(ids, w.RunID)
	}
	return ids
}

// NeedsPerson reports that a stopped item starts nothing until a person acts.
func (s State) NeedsPerson(w WorkItem) bool {
	return w.Phase == PhaseBlocked || w.Phase == PhaseFailed && !attemptLeft(s, w)
}

// attemptLeft reports whether a failed item may still be tried under its
// approval, or has an attempt that has not reported.
func attemptLeft(s State, w WorkItem) bool {
	if _, open := openIntentOf(s, w.ID); open {
		return true
	}
	a := w.Approved
	if a == nil || SpecDigest(w) != a.SpecDigest {
		return false
	}
	under := normalRunsUnder(s, w, *a)
	return under < a.Attempts && (under == 0 || failedUnder(s, w.ID, a.At, a.SpecDigest))
}

// upstreamState reads what w's `@item:` and publications_from upstreams allow:
// dead is why one never will be built on, wait that one is not yet, and early
// the running ones that already published all w takes from them.
func (c *cycle) upstreamState(ctx context.Context, w WorkItem, read map[string]upstreamAnswer) (dead string, wait bool, early []string) {
	byItem := WorkItem{Context: w.Context}.Upstreams()
	for _, id := range w.Upstreams() {
		up, ok := c.state.Item(id)
		if !ok {
			continue
		}
		switch up.Phase {
		case PhaseCancelled:
			return id + " was cancelled", false, nil
		case PhaseFailed:
			if !attemptLeft(c.state, up) {
				return id + " failed with no attempt left", false, nil
			}
			continue
		case PhaseRunning:
			// A running run's head still moves, so `@item:` waits for review.
			if slices.Contains(byItem, id) {
				continue
			}
		case PhaseReview, PhaseDone:
		default:
			continue
		}
		var names []string
		for _, e := range w.PublicationsFrom {
			if from, name, _ := strings.Cut(e, ":"); from == id {
				names = append(names, name)
			}
		}
		// A merged upstream taken by `@item:` alone is its default branch (D4876).
		if up.Phase == PhaseDone && len(names) == 0 {
			continue
		}
		if c.tick.Upstream == nil {
			wait = true
			continue
		}
		got, ok := read[id]
		if !ok {
			got.rec, got.err = c.tick.Upstream(ctx, up.Repo, runIDsOf(c.state, up))
			read[id] = got
		}
		// Unreadable is not absent: the item waits, and the cycle goes on.
		if got.err != nil {
			wait = true
			continue
		}
		rec := usableIn(up.Phase, got.rec)
		if rec == nil && len(names) == 0 {
			wait = true
		}
		usable := true
		for _, name := range names {
			var p runstore.Publication
			found := false
			if rec != nil {
				// A name recorded twice is a publication nobody can take.
				var err error
				if p, found, err = rec.FindPublication(name); err != nil {
					found = false
				}
			}
			published := found && (p.Status == runstore.PublicationPublished || p.Status == runstore.PublicationReused)
			usable = usable && published
			switch {
			case up.Phase == PhaseRunning:
				// Missing or failed is not dead: the run may still publish it.
			case !found || p.Status == runstore.PublicationFailed:
				return id + " has no publication " + name, false, nil
			case !published:
				wait = true
			}
		}
		if up.Phase == PhaseRunning && usable {
			early = append(early, id)
		}
	}
	return "", wait, early
}

const supersededEnd = "; the release bump will replace it"

// supersededNoteRE is a whole note supersededNote wrote, the only one it replaces.
var supersededNoteRE = regexp.MustCompile(`^[a-z0-9-]+ \S+ is superseded by \S+(, [a-z0-9-]+ \S+ is superseded by \S+)*` + supersededEnd + `$`)

// supersededNote names the versions w's launch pinned that its upstreams have
// since replaced, "" where none is (R8 of docs/early-publish). It answers false
// where the note is to be left alone: another's, or an upstream's record does
// not tell. It reads only what upstreamState read this cycle.
func supersededNote(s State, w WorkItem, read map[string]upstreamAnswer) (string, bool) {
	if w.Phase != PhaseRunning && w.Phase != PhaseReview || w.Note != "" && !supersededNoteRE.MatchString(w.Note) {
		return "", false
	}
	if w.Bump != nil && w.Bump.Done {
		return "", true
	}
	pinned := map[string]PublicationInput{}
	for _, it := range s.Intents {
		if IntentItem(it.ID) != w.ID || it.isBump() {
			continue
		}
		for _, in := range it.PublicationInputs {
			pinned[in.Name] = in
		}
	}
	pairs := ""
	for _, e := range w.PublicationsFrom {
		id, name, _ := strings.Cut(e, ":")
		in, ok := pinned[name]
		if !ok {
			continue
		}
		up, found := s.Item(id)
		rec := usableIn(up.Phase, read[id].rec)
		// A run id starts with its time: an older run's version replaces nothing.
		if !found || rec == nil || rec.RunID < in.Run {
			return "", false
		}
		p, found, err := rec.FindPublication(name)
		if err != nil || !found || p.Status != runstore.PublicationPublished && p.Status != runstore.PublicationReused ||
			!publicationVersionRE.MatchString(p.Version) {
			return "", false
		}
		if p.Version == in.Version {
			continue
		}
		pair := name + " " + in.Version + " is superseded by " + p.Version
		if pairs != "" {
			pair = ", " + pair
		}
		// A note cut at its limit would not be known as this rule's own again.
		if over(pairs+pair+supersededEnd, MaxNoteRunes) {
			break
		}
		pairs += pair
	}
	if pairs == "" {
		return "", true
	}
	return cleanLine(pairs+supersededEnd, MaxNoteRunes), true
}

// writeNotes writes the notes the bound node has room for. One is optional, so
// a refused note is dropped, and none grows the node past the compaction target,
// where it would take the room of a write that matters.
func (c *cycle) writeNotes(ctx context.Context, notes []Op) error {
	next := c.state
	var kept []Op
	for _, op := range notes[:min(len(notes), MaxOps)] {
		ops := append(slices.Clone(kept), op)
		got, err := Apply(c.state, Patch{BaseRev: c.state.Rev, Ops: ops}, Actor{Class: Daemon, Now: c.now})
		if err != nil || stateBytes(got) > max(CompactTarget, stateBytes(next)) {
			continue
		}
		next, kept = got, ops
	}
	if len(kept) == 0 {
		return nil
	}
	return c.commit(ctx, next)
}

// upstream holds the bound node's items until their upstreams can be built on,
// hands an item with a dead upstream to a person (D4871, D4872), and notes a
// launched one whose version is superseded (D5502).
func (c *cycle) upstream(ctx context.Context) error {
	for k := range c.cross {
		if strings.HasPrefix(k, upstreamWait) || strings.HasPrefix(k, upstreamEarly) {
			delete(c.cross, k)
		}
	}
	read := map[string]upstreamAnswer{}
	var ops, notes []Op
	var told []Notification
	for _, w := range c.state.WorkItems {
		if w.Phase.Done() || len(w.Upstreams()) == 0 {
			continue
		}
		dead, wait, early := c.upstreamState(ctx, w, read)
		if c.cross == nil {
			c.cross = crossPhases{}
		}
		if wait || dead != "" {
			c.cross[upstreamWait+w.ID] = ""
		}
		for _, id := range early {
			c.cross[earlyKey(w.ID, id)] = ""
		}
		if dead == "" {
			if note, ok := supersededNote(c.state, w, read); ok && note != w.Note {
				notes = append(notes, Op{Op: OpWorkItemUpsert, WorkItem: &WorkItemOp{ID: w.ID, Note: &note}})
			}
			continue
		}
		// A full patch leaves the rest to the next cycle; their wait keys above
		// still hold them.
		if len(ops) >= MaxOps-1 {
			continue
		}
		id := upstreamDecisionID(w.ID)
		_, asked := c.state.Decision(id)
		op := WorkItemOp{ID: w.ID}
		if w.Phase == PhaseQueued {
			blocked := PhaseBlocked
			op.Phase = &blocked
		}
		if !asked {
			note := "upstream " + dead
			op.Note = &note
			question := fmt.Sprintf("%s cannot build on its upstream: %s. Fix the upstream, edit %s or cancel it.", w.ID, dead, w.ID)
			ops = append(ops, Op{Op: OpDecisionAdd, Decision: &DecisionOp{ID: id, Question: question, WaitingOn: OnPerson}})
			told = append(told, Notification{Kind: NotifyDecisionNeeded, Subject: id, Text: question})
		}
		if op.Phase != nil || op.Note != nil {
			ops = append(ops, Op{Op: OpWorkItemUpsert, WorkItem: &op})
		}
	}
	if c.nodeCross == nil {
		c.nodeCross = map[int]crossPhases{}
	}
	c.nodeCross[c.at] = maps.Clone(c.cross)
	if len(ops) == 0 {
		return c.writeNotes(ctx, notes)
	}
	next, ok, err := c.applyOrCompact(ctx, c.state, Patch{BaseRev: c.state.Rev, Ops: ops}, Actor{Class: Daemon, Now: c.now})
	if err != nil || !ok {
		return err
	}
	if err := c.commit(ctx, next); err != nil {
		return err
	}
	for _, n := range told {
		c.say(ctx, n)
	}
	return c.writeNotes(ctx, notes)
}

func upstreamDecisionID(itemID string) string {
	if id := itemID + upstreamTransition; idRE.MatchString(id) {
		return id
	}
	sum := sha256.Sum256([]byte(itemID))
	return fmt.Sprintf("%x", sum[:16]) + upstreamTransition
}
