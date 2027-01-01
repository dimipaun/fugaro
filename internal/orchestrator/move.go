package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// QueueDB is what a move reads and writes through.
type QueueDB interface {
	CAS
	ShardDB
	ServerNow() (time.Time, bool)
}

// MoveQueue moves the state node and every plan's node of one orchestrator into
// another's, with the claims of its plan tasks. It returns the items it moved,
// or would move under dry, and the ids both queues held with other content,
// where the target's copy was kept. The standing backlog is the project's and
// stays (PathBacklog).
//
// Each node is copied before it is taken away, and taken away only at the
// revision that was copied, so a write that lands in between is copied too and
// a move that stops halfway loses nothing: the next one finishes it.
func MoveQueue(ctx context.Context, db QueueDB, from, to, role string, dry bool) (moved []WorkItem, kept []string, err error) {
	plans, err := PlanNames(ctx, db, from)
	if err != nil {
		return nil, nil, err
	}
	shards := []Shard{ShardState}
	for _, p := range plans {
		shards = append(shards, PlanShard(p))
	}
	var errs []error
	for _, shard := range shards {
		items, both, err := moveNode(ctx, db, from, to, role, shard, dry)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", ShardName(shard), err))
			continue
		}
		moved, kept = append(moved, items...), append(kept, both...)
	}
	return moved, kept, errors.Join(errs...)
}

// MoveTarget is the queue a move of from's goes to: to, or the queue another
// person's cut-off move already copied an item into, which an approval both
// hold shows. Sent to a third queue, the item could start in two.
func MoveTarget(ctx context.Context, db QueueDB, from, to, role string) string {
	// A node that cannot be read holds no move back: to is the answer without it.
	ids, _ := NodeIDs(ctx, db)
	plans, _ := PlanNames(ctx, db, from)
	shards := []Shard{ShardState}
	for _, p := range plans {
		shards = append(shards, PlanShard(p))
	}
	target := to
	for _, shard := range shards {
		src, err := ReadShard(ctx, db, from, role, shard)
		if err != nil {
			continue
		}
		for _, id := range ids {
			if id == from || projectOf(id) != projectOf(from) {
				continue
			}
			s, err := ReadShard(ctx, db, id, role, shard)
			if err != nil || !slices.ContainsFunc(src.WorkItems, func(w WorkItem) bool {
				o, ok := s.Item(w.ID)
				return ok && w.Approved != nil && reflect.DeepEqual(o.Approved, w.Approved)
			}) {
				continue
			}
			if id == to {
				return to
			}
			target = id
		}
	}
	return target
}

func moveNode(ctx context.Context, db QueueDB, from, to, role string, shard Shard, dry bool) ([]WorkItem, []string, error) {
	src, err := NewNode(NodeOptions{DB: db, AgentID: from, Role: role, Shard: shard})
	if err != nil {
		return nil, nil, err
	}
	dst, err := NewNode(NodeOptions{DB: db, AgentID: to, Role: role, Shard: shard})
	if err != nil {
		return nil, nil, err
	}
	copied := map[string]bool{}
	for range leaseAttempts {
		s, etag, err := src.Load(ctx)
		if err != nil {
			return nil, nil, err
		}
		if len(s.WorkItems) == 0 && len(s.Decisions) == 0 && len(s.Facts) == 0 && len(s.Archived) == 0 && s.Goal == "" {
			return nil, nil, nil
		}
		t, at, err := dst.Load(ctx)
		if err != nil {
			return nil, nil, err
		}
		next, moved, kept := mergeQueue(t, s, copied)
		if now, ok := db.ServerNow(); ok {
			dropHistory(&next, now)
		}
		if dry {
			return moved, kept, nil
		}
		// Settled in the same write as the copy, so that a move cut off after it
		// leaves nothing to start twice.
		tasks, err := claimedTasks(ctx, db, s, shard)
		if err != nil {
			return nil, nil, err
		}
		for _, task := range tasks {
			if err := settleClash(ctx, db, &next, s, t, moved, task); err != nil {
				return nil, nil, err
			}
		}
		err = dst.Save(ctx, next, at)
		if errors.Is(err, ErrStateMoved) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		for _, w := range moved {
			copied[w.ID] = true
		}
		for _, task := range tasks {
			// An item the target had of its own could run a finished task again,
			// unless it ran already and only a person's new word starts it. The
			// claim left behind is for Claim.TakeApproved.
			own := slices.ContainsFunc(next.WorkItems, func(w WorkItem) bool {
				again := w.Attempts > 0 && (w.Approved == nil || AttemptsUnder(next, w.ID, w.Approved.At) == 0)
				return !again && samePlanTask(w.PlanTask, task) && !slices.ContainsFunc(moved, func(m WorkItem) bool { return m.ID == w.ID })
			})
			if err := handOverClaim(ctx, db, from, to, task, own); err != nil {
				return nil, nil, err
			}
		}
		err = db.PutIfMatch(ctx, src.Path(), string(etag), nil)
		if err == nil {
			return moved, kept, nil
		}
		if !errors.Is(err, rtdb.ErrPrecondition) {
			return nil, nil, err
		}
	}
	return nil, nil, fmt.Errorf("%w: it was written during every attempt to move it", ErrStateMoved)
}

// settleClash takes the approval off an item of one plan task when the queue it
// was not in is running the task, or finished it without this item's queue
// knowing: that approval was not given over the other run (#7596). The item keeps
// a note, and a new approval starts it.
func settleClash(ctx context.Context, db CAS, next *State, src, dst State, moved []WorkItem, task string) error {
	path, err := ClaimPath(ItemRef{Orchestrator: src.AgentID, Item: task})
	if err != nil {
		return err
	}
	c := Claim{db: db, agentID: src.AgentID}
	_, claim, _, err := c.read(ctx, path)
	if err != nil {
		return err
	}
	for i := range next.WorkItems {
		w := &next.WorkItems[i]
		if !samePlanTask(w.PlanTask, task) || w.Approved == nil && w.SpentApprovalAt == nil ||
			!w.Phase.Startable() && w.Phase != PhaseRunning {
			continue
		}
		own, other := dst, src
		if slices.ContainsFunc(moved, func(m WorkItem) bool { return m.ID == w.ID }) {
			own, other = src, dst
		}
		note, known := "", false
		finished := claim.Finished && claim.Holder == other.AgentID
		for _, o := range other.WorkItems {
			if !samePlanTask(o.PlanTask, task) || o.RunID == "" {
				continue
			}
			run := o.RunID
			it, open := openIntentOf(other, o.ID)
			if open {
				run = it.RunID
			}
			switch {
			case slices.ContainsFunc(own.Intents, func(it Intent) bool {
				return it.RunID == run && (it.Outcome != "" || IntentItem(it.ID) == w.ID)
			}):
				known = true
			case open || o.Phase == PhaseRunning || o.Phase == PhaseReview:
				note = fmt.Sprintf("run %s of the other queue was on this task when the queues merged: approve it again if it still needs a run", run)
			case o.Phase == PhaseDone:
				finished = true
			}
		}
		if note == "" && finished && !known {
			note = "the other queue finished this task, maybe after this approval: approve it again to run it once more"
		}
		if note == "" {
			continue
		}
		next.revoke(w)
		w.SpentApprovalAt, w.SpentApprovalBy, w.Note = nil, "", note
		if w.Phase != PhaseRunning {
			w.Phase, w.Note = PhaseBlocked, blockNoteMark+note
		}
	}
	return nil
}

// claimedTasks is every plan task of one node that may be claimed: its items', and
// those it no longer carries, whose archived line does not name the plan
// task. Any other item's claim is keyed by its orchestrator, so the target takes
// a new one.
func claimedTasks(ctx context.Context, db QueueDB, s State, shard Shard) ([]string, error) {
	var tasks []string
	for _, w := range s.WorkItems {
		if w.PlanTask != "" {
			tasks = append(tasks, w.PlanTask)
		}
	}
	keys, err := db.Keys(ctx, ClaimsRoot)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if t, err := budget.Unkey(key); err == nil && isPlanTask(t) && LaunchShard(t) == shard && !slices.Contains(tasks, t) {
			tasks = append(tasks, t)
		}
	}
	return tasks, nil
}

// handOverClaim gives from's claim of a plan task to to, which could never
// start the task again otherwise (Claim.Take). keepFinished leaves a finished one,
// stamped now: every approval from then on is later than the finish.
func handOverClaim(ctx context.Context, db QueueDB, from, to, task string, keepFinished bool) error {
	path, err := ClaimPath(ItemRef{Orchestrator: from, Item: task})
	if err != nil {
		return err
	}
	c := Claim{db: db, agentID: from}
	for range claimAttempts {
		etag, doc, found, err := c.read(ctx, path)
		if err != nil || !found || doc.Holder != from {
			return err
		}
		if doc.Finished && keepFinished {
			now, ok := db.ServerNow()
			if !ok {
				return ErrNoServerTime
			}
			doc.At = stamp(now)
		} else {
			doc.Holder = to
		}
		if err := db.PutIfMatch(ctx, path, etag, doc); !errors.Is(err, rtdb.ErrPrecondition) {
			return err
		}
	}
	return ErrClaimContention
}

// dropHistory makes room in a merged queue that is over a count cap, by the rules
// every compaction drops by (Retain), so that finished work never keeps live work
// from moving. Facts stay: they are a person's, and have no age.
func dropHistory(s *State, now time.Time) {
	if len(s.WorkItems) > MaxWorkItems {
		s.WorkItems, s.Archived, _ = retainItems(*s, now)
		pruneOrphanHolds(s)
	}
	if len(s.Decisions) > MaxDecisions {
		s.Decisions = retainDecisions(s.Decisions, now)
	}
	if len(s.Intents) > MaxIntents {
		s.Intents = retainIntents(*s, now)
	}
}

// goesOnUnknown reports whether s has a run of the item going that other never
// recorded.
func goesOnUnknown(s, other State, itemID string) bool {
	it, ok := openIntentOf(s, itemID)
	return ok && !slices.ContainsFunc(other.Intents, func(o Intent) bool { return o.RunID == it.RunID })
}

// appendAttempts moves src's attempts of an item behind dst's, which counted its
// own from 1 too, and answers the last one's number. A run both hold is one attempt.
func appendAttempts(dst, src *State, itemID string) int {
	src.Intents = slices.DeleteFunc(src.Intents, func(it Intent) bool {
		if IntentItem(it.ID) != itemID {
			return false
		}
		if i := slices.IndexFunc(dst.Intents, func(o Intent) bool { return o.RunID == it.RunID }); i < 0 {
			it.ID = IntentID(itemID, attemptsCommitted(*dst, itemID)+1)
			dst.Intents = append(dst.Intents, it)
		} else if dst.Intents[i].Outcome == "" {
			dst.Intents[i].Outcome = it.Outcome
		}
		return true
	})
	return attemptsCommitted(*dst, itemID)
}

// mergeQueue is dst with src's work in it, the items it took from src, and the
// ids whose copy in dst it kept over another in src.
//
// Of an item both hold, the copy whose run is going and unknown to the other
// stands, then the one with more attempts, then the one this
// same move wrote a moment ago (copied), then dst's: dst's daemon may have
// worked it since a move that stopped halfway. An item dst archived is finished
// and does not come back, unless this same move archived it (dropHistory). Of a
// decision, a fact or an archived line both carry, dst's stands.
func mergeQueue(dst, src State, copied map[string]bool) (next State, moved []WorkItem, kept []string) {
	next, src = dst.Clone(), src.Clone()
	left := map[string]bool{}
	for _, w := range src.WorkItems {
		i := slices.IndexFunc(next.WorkItems, func(o WorkItem) bool { return o.ID == w.ID })
		switch {
		case i < 0 && !copied[w.ID] && slices.ContainsFunc(next.Archived, func(a Archived) bool { return a.ID == w.ID }):
			left[w.ID] = true
			continue
		case i < 0:
			next.WorkItems = append(next.WorkItems, w)
		case goesOnUnknown(next, src, w.ID):
			left[w.ID] = true
			kept = append(kept, w.ID)
			continue
		case goesOnUnknown(src, next, w.ID):
			// Both queues ran it: the count src kept never saw dst's runs.
			at, _ := ladderCoveredAt(w)
			for _, it := range next.Intents {
				if IntentItem(it.ID) == w.ID && it.ApprovalAt.Equal(at) && it.Kind != IntentLand &&
					!slices.ContainsFunc(src.Intents, func(o Intent) bool { return o.RunID == it.RunID }) {
					spendRun(&next, &w)
				}
			}
			w.Attempts = max(w.Attempts, appendAttempts(&next, &src, w.ID))
			next.WorkItems[i] = w
		case w.Attempts > next.WorkItems[i].Attempts,
			copied[w.ID] && w.Attempts == next.WorkItems[i].Attempts,
			reflect.DeepEqual(next.WorkItems[i], w):
			next.WorkItems[i] = w
		default:
			left[w.ID] = true
			kept = append(kept, w.ID)
			continue
		}
		moved = append(moved, w)
	}
	for _, it := range src.Intents {
		if left[IntentItem(it.ID)] {
			continue
		}
		if i := slices.IndexFunc(next.Intents, func(o Intent) bool { return o.ID == it.ID }); i >= 0 {
			next.Intents[i] = it
			continue
		}
		next.Intents = append(next.Intents, it)
	}
	for _, d := range src.Decisions {
		if _, ok := next.Decision(d.ID); !ok {
			next.Decisions = append(next.Decisions, d)
		}
	}
	for _, a := range src.Archived {
		// An id may have been archived twice, and its newest line holds its count.
		if !slices.ContainsFunc(dst.Archived, func(o Archived) bool { return o.ID == a.ID && o.At.Equal(a.At) }) {
			next.Archived = append(next.Archived, a)
		}
	}
	// Whichever copy of an item stands, a session goes on with the lower count.
	for _, q := range []State{dst, src} {
		for _, w := range q.WorkItems {
			i, ok := next.indexOf(w.ID)
			if !ok || onParentsCount(w) {
				continue
			}
			o := &next.WorkItems[i]
			if n, had := countLeft(next, *o); q.keeps(w) != nil && (!had || *q.keeps(w) < n) {
				o.RunsKept = q.keeps(w)
			}
		}
	}
	// History never keeps live work from moving.
	slices.SortStableFunc(next.Archived, func(a, b Archived) int { return a.At.Compare(b.At) })
	next.Archived = next.Archived[max(0, len(next.Archived)-MaxArchived):]
	if next.Facts == nil {
		next.Facts = map[string]Fact{}
	}
	for k, f := range src.Facts {
		if _, ok := next.Facts[k]; !ok {
			next.Facts[k] = f
		}
	}
	if next.Goal == "" {
		next.Goal = src.Goal
	}
	// A queue already raised carries fields the other version has no room for.
	next.SchemaVersion = max(dst.SchemaVersion, src.SchemaVersion)
	next.Rev++
	return next, moved, kept
}
