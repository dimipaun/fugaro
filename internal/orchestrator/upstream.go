package orchestrator

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/runstore"
)

// UpstreamRead is upstreamRecord: the newest ready, succeeded run record of
// repo on the pull request the runs of one item opened or followed, and nil
// where there is none (F21). It warns of its own errors.
type UpstreamRead func(ctx context.Context, repo string, runIDs []string) (*runstore.Record, error)

// upstreamWait prefixes the crossPhases key of an item whose upstream is at
// review or done but has nothing to build on yet. No reference holds a colon.
const upstreamWait = "upstream:"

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
	return (w.Phase == PhaseBlocked || w.Phase == PhaseFailed) && !attemptLeft(s, w)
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
// dead is why one never will be built on, and wait that one is not yet.
func (c *cycle) upstreamState(ctx context.Context, w WorkItem, read map[string]upstreamAnswer) (dead string, wait bool) {
	for _, id := range w.Upstreams() {
		up, ok := c.state.Item(id)
		if !ok {
			continue
		}
		switch up.Phase {
		case PhaseCancelled:
			return id + " was cancelled", false
		case PhaseFailed:
			if !attemptLeft(c.state, up) {
				return id + " failed with no attempt left", false
			}
			continue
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
		rec := got.rec
		if rec == nil && len(names) == 0 {
			wait = true
		}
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
			switch {
			case !found || p.Status == runstore.PublicationFailed:
				return id + " has no publication " + name, false
			case p.Status != runstore.PublicationPublished && p.Status != runstore.PublicationReused:
				wait = true
			}
		}
	}
	return "", wait
}

// upstream holds the bound node's items until their upstreams can be built on,
// and hands an item with a dead upstream to a person (D4871, D4872).
func (c *cycle) upstream(ctx context.Context) error {
	for k := range c.cross {
		if strings.HasPrefix(k, upstreamWait) {
			delete(c.cross, k)
		}
	}
	read := map[string]upstreamAnswer{}
	var ops []Op
	var told []Notification
	for _, w := range c.state.WorkItems {
		if w.Phase.Done() || len(w.Upstreams()) == 0 {
			continue
		}
		dead, wait := c.upstreamState(ctx, w, read)
		if wait || dead != "" {
			if c.cross == nil {
				c.cross = crossPhases{}
			}
			c.cross[upstreamWait+w.ID] = ""
		}
		// A full patch leaves the rest to the next cycle; their wait keys above
		// still hold them.
		if dead == "" || len(ops) >= MaxOps-1 {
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
		return nil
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
	return nil
}

func upstreamDecisionID(itemID string) string {
	if id := itemID + upstreamTransition; idRE.MatchString(id) {
		return id
	}
	sum := sha256.Sum256([]byte(itemID))
	return fmt.Sprintf("%x", sum[:16]) + upstreamTransition
}
