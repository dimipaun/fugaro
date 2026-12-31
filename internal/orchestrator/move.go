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
		tasks, err := claimedTasks(ctx, db, s, shard)
		if err != nil {
			return nil, nil, err
		}
		for _, task := range tasks {
			// An item the target had of its own could run a finished task again,
			// unless it ran already and only a person's new word starts it.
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
// start the task again otherwise (Claim.Take). keepFinished leaves a finished one.
func handOverClaim(ctx context.Context, db CAS, from, to, task string, keepFinished bool) error {
	path, err := ClaimPath(ItemRef{Orchestrator: from, Item: task})
	if err != nil {
		return err
	}
	c := Claim{db: db, agentID: from}
	for range claimAttempts {
		etag, doc, found, err := c.read(ctx, path)
		if err != nil || !found || doc.Holder != from || doc.Finished && keepFinished {
			return err
		}
		doc.Holder = to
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

// mergeQueue is dst with src's work in it, the items it took from src, and the
// ids whose copy in dst it kept over another in src.
//
// Of an item both hold, the copy with more attempts stands, then the one this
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
		if !slices.ContainsFunc(next.Archived, func(o Archived) bool { return o.ID == a.ID }) {
			next.Archived = append(next.Archived, a)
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
	next.SchemaVersion = SchemaVersion
	next.Rev++
	return next, moved, kept
}
