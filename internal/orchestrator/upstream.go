package orchestrator

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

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

// runIDsOf is every run id the state records for one item's code: a review or a
// judge run leaves none to build on.
func runIDsOf(s State, w WorkItem) []string {
	var ids []string
	for _, it := range s.Intents {
		if IntentItem(it.ID) == w.ID && !it.Judges() {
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
	if s.split(w) {
		return slices.ContainsFunc(s.piecesOf(w.ID), func(p WorkItem) bool { return p.Phase == PhaseCancelled || s.NeedsPerson(p) })
	}
	return w.Phase == PhaseBlocked || w.Phase == PhaseFailed && !attemptLeft(s, w)
}

// attemptLeft reports whether a failed item may still be tried under its
// approval, or has an attempt that has not reported.
func attemptLeft(s State, w WorkItem) bool {
	if _, open := openIntentOf(s, w.ID); open {
		return true
	}
	a := w.Approved
	if a == nil || SpecDigest(w) != a.SpecDigest || runsLeft(s, w) == 0 {
		return false
	}
	under := normalRunsUnder(s, w, *a)
	return under < a.Attempts && (under == 0 || failedUnder(s, w.ID, a.At, a.SpecDigest))
}

// upstreamState reads what w's `@item:` and publications_from upstreams allow:
// dead is why one never will be built on, wait that one is not yet, and early
// the running ones that already published all w takes from them. through is what
// the run index was folded through before this cycle read any record.
func (c *cycle) upstreamState(ctx context.Context, w WorkItem, read map[string]upstreamAnswer, through time.Time) (dead string, wait bool, early []string) {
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
			c.unread(w, got.err)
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
			// A new run or the merge is a new question, so its miss starts over.
			key := c.missingKey(w.ID) + strings.Join([]string{id, name, string(up.Phase), up.RunID}, "/")
			if published {
				delete(c.tick.missing, key)
			}
			switch {
			case up.Phase == PhaseRunning:
				// Missing or failed is not dead: the run may still publish it.
			case up.Phase == PhaseReview && c.going(got.rec):
				// A follow-up may still make it ready.
				wait = true
			case !found || p.Status == runstore.PublicationFailed:
				if c.absent(w, key, through) {
					return id + " has no publication " + name, false, nil
				}
				wait = true
				if !through.IsZero() && c.now.Sub(through) > staleIndex {
					c.unread(w, fmt.Errorf("the run index was last folded at %s", through.UTC().Format(time.RFC3339)))
				} else if c.indexErr != nil {
					c.unread(w, c.indexErr)
				}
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

// missingKey starts the key of each of the bound node's item's misses.
func (c *cycle) missingKey(itemID string) string { return c.nodeName(c.at) + "/" + itemID + "/" }

// forgetMissing makes the item's next miss its first.
func (c *cycle) forgetMissing(itemID string) {
	maps.DeleteFunc(c.tick.missing, func(k string, _ time.Time) bool { return strings.HasPrefix(k, c.missingKey(itemID)) })
}

// going reports whether a record that says running is of a run inside its own
// limit: a killed run's says so for ever.
func (c *cycle) going(rec *runstore.Record) bool {
	if rec == nil || rec.Status != runstore.StatusRunning {
		return false
	}
	end := rec.StartedAt.Add(handMadeLimit)
	if rec.Deadline != nil {
		end = *rec.Deadline
	}
	return c.now.Before(end)
}

// absent reports whether an upstream's publication, missing from its runs as
// read this cycle, is missing for good: the index of its later runs lags, so
// only one folded through the first miss tells.
func (c *cycle) absent(w WorkItem, key string, through time.Time) bool {
	if w.Phase == PhaseBlocked {
		return false // a person has it, and its requeue looks afresh
	}
	since, seen := c.tick.missing[key]
	if !seen {
		if c.tick.missing == nil {
			c.tick.missing = map[string]time.Time{}
		}
		c.tick.missing[key] = c.now
	}
	return seen && through.After(since)
}

// staleIndex is two folds of the run index, which is folded every 15 minutes.
const staleIndex = 30 * time.Minute

// unread keeps why the bound node's item cannot be told what its upstream made.
func (c *cycle) unread(w WorkItem, err error) {
	if c.unreadUpstream == nil {
		c.unreadUpstream = map[string]error{}
	}
	c.unreadUpstream[sweepKey(c.state.AgentID, w)] = err
}

const supersededEnd = "; the release bump will replace it"

// supersededNoteRE is a whole note writeNotes wrote, the only one it replaces.
var supersededNoteRE = regexp.MustCompile(`^[a-z0-9-]+ \S+ is superseded by \S+(, [a-z0-9-]+ \S+ is superseded by \S+)*` + supersededEnd + `$`)

// itemNote is what one item's superseded note should say, pair by pair.
type itemNote struct {
	item  WorkItem
	pairs []string
}

func noteOf(pairs []string) string {
	if len(pairs) == 0 {
		return ""
	}
	return strings.Join(pairs, ", ") + supersededEnd
}

// pairsOf is the pairs a note of this rule's own says.
func pairsOf(note string) []string {
	return strings.Split(strings.TrimSuffix(note, supersededEnd), ", ")
}

// supersededPairs names the versions w's launch pinned that its upstreams have
// since replaced, none where none is (R8 of docs/early-publish). It answers false
// where the note is another's, and keeps what the note says of an upstream whose
// record does not tell. It reads only what upstreamState read this cycle.
func supersededPairs(s State, w WorkItem, read map[string]upstreamAnswer) ([]string, bool) {
	if w.Phase != PhaseRunning && w.Phase != PhaseReview || w.Note != "" && !supersededNoteRE.MatchString(w.Note) {
		return nil, false
	}
	if w.Bump != nil && w.Bump.Done {
		return nil, true
	}
	pinned := map[string]PublicationInput{}
	for _, it := range s.Intents {
		if IntentItem(it.ID) != w.ID || !it.ownRun() {
			continue
		}
		for _, in := range it.PublicationInputs {
			pinned[in.Name] = in
		}
	}
	said := pairsOf(w.Note)
	var pairs []string
	for _, e := range w.PublicationsFrom {
		id, name, _ := strings.Cut(e, ":")
		in, ok := pinned[name]
		if !ok {
			continue
		}
		up, _ := s.Item(id)
		version := heldVersion(usableIn(up.Phase, read[id].rec), in)
		if version == in.Version {
			continue
		}
		pair := name + " " + in.Version + " is superseded by "
		if version != "" {
			pair += version
		} else if i := slices.IndexFunc(said, func(p string) bool { return strings.HasPrefix(p, pair) }); i >= 0 {
			pair = said[i]
		} else {
			continue
		}
		pairs = append(pairs, pair)
	}
	return pairs, true
}

// heldVersion is the version rec holds of in's publication, "" where it does not tell.
func heldVersion(rec *runstore.Record, in PublicationInput) string {
	// A run id starts with its time: an older run's version replaces nothing.
	if rec == nil || rec.RunID < in.Run {
		return ""
	}
	p, found, err := rec.FindPublication(in.Name)
	if err != nil || !found || p.Status != runstore.PublicationPublished && p.Status != runstore.PublicationReused ||
		!publicationVersionRE.MatchString(p.Version) {
		return ""
	}
	return p.Version
}

// writeNotes writes the notes the bound node has room for. One is optional, so
// none grows the node past the compaction target, where it would take the room
// of a write that matters: a pair that does not fit is left out, and a stale one
// never stays. A pair the item already says goes first, so an upstream read only
// now and then never swaps it.
func (c *cycle) writeNotes(ctx context.Context, notes []itemNote) error {
	next := c.state
	var kept []Op
	for _, n := range notes[:min(len(notes), MaxOps)] {
		said := pairsOf(n.item.Note)
		first := slices.Clone(n.pairs)
		slices.SortStableFunc(first, func(a, b string) int {
			switch had := slices.Contains(said, a); {
			case had == slices.Contains(said, b):
				return 0
			case had:
				return -1
			}
			return 1
		})
		var pairs []string
		best, ops := next, kept
		try := func(pairs []string) bool {
			note := noteOf(pairs)
			with := append(slices.Clone(kept), Op{Op: OpWorkItemUpsert, WorkItem: &WorkItemOp{ID: n.item.ID, Note: &note}})
			got, err := Apply(c.state, Patch{BaseRev: c.state.Rev, Ops: with}, Actor{Class: Daemon, Now: c.now})
			if err != nil || over(note, MaxNoteRunes) || stateBytes(got) > max(CompactTarget, stateBytes(next)) {
				return false
			}
			best, ops = got, with
			return true
		}
		for _, p := range first {
			with := slices.DeleteFunc(slices.Clone(n.pairs), func(q string) bool { return q != p && !slices.Contains(pairs, q) })
			if try(with) {
				pairs = with
			}
		}
		if noteOf(pairs) == n.item.Note || len(pairs) == 0 && !try(nil) {
			continue
		}
		next, kept = best, ops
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
	delete(c.cross, movesKey)
	if c.movesOn() {
		if c.cross == nil {
			c.cross = crossPhases{}
		}
		c.cross[movesKey] = ""
	}
	var through time.Time
	// Read before any record, so a fold in between never makes a miss a fact.
	c.indexErr = nil
	if len(c.tick.missing) > 0 && c.tick.IndexedThrough != nil {
		if through, c.indexErr = c.tick.IndexedThrough(ctx); c.indexErr != nil {
			through = time.Time{}
		}
	}
	read := map[string]upstreamAnswer{}
	var ops []Op
	var notes, clears []itemNote
	var told []Notification
	for _, w := range c.state.WorkItems {
		if w.Phase.Done() || w.Phase == PhaseBlocked {
			c.forgetMissing(w.ID)
		}
		if w.Phase.Done() || len(w.Upstreams()) == 0 {
			continue
		}
		dead, wait, early := c.upstreamState(ctx, w, read, through)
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
			if pairs, ok := supersededPairs(c.state, w, read); ok && noteOf(pairs) != w.Note {
				if len(pairs) == 0 {
					clears = append(clears, itemNote{item: w})
				} else {
					notes = append(notes, itemNote{w, pairs})
				}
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
	// The clears go first: they make the room the others need.
	notes = append(clears, notes...)
	if len(ops) == 0 {
		return c.writeNotes(ctx, notes)
	}
	next, ok, err := c.applyOrCompact(ctx, c.state, Patch{BaseRev: c.state.Rev, Ops: ops}, Actor{Class: Daemon, Now: c.now})
	if err != nil {
		return err
	}
	if !ok {
		// The next cycle asks again, in the room the clears leave.
		return c.writeNotes(ctx, clears)
	}
	if err := c.commit(ctx, next); err != nil {
		return err
	}
	for _, op := range ops {
		if op.WorkItem != nil {
			c.forgetMissing(op.WorkItem.ID)
		}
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
