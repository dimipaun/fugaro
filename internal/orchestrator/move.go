package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// QueueDB is what a move reads and writes through.
type QueueDB interface {
	CAS
	ShardDB
}

// MoveQueue moves the state node and every plan's node of one orchestrator into
// another's, and returns the items it moved, or would move under dry. The
// standing backlog is the project's and stays (PathBacklog).
//
// Each node is copied before it is taken away, and taken away only at the
// revision that was copied, so a write that lands in between is copied too and
// a move that stops halfway loses nothing: the next one finds equal items and
// finishes. A node holding an item the target has under the same id with other
// content stays where it is, and is in the error.
func MoveQueue(ctx context.Context, db QueueDB, from, to, role string, dry bool) ([]WorkItem, error) {
	plans, err := PlanNames(ctx, db, from)
	if err != nil {
		return nil, err
	}
	shards := []Shard{ShardState}
	for _, p := range plans {
		shards = append(shards, PlanShard(p))
	}
	var moved []WorkItem
	var errs []error
	for _, shard := range shards {
		items, err := moveNode(ctx, db, from, to, role, shard, dry)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", ShardName(shard), err))
			continue
		}
		moved = append(moved, items...)
	}
	return moved, errors.Join(errs...)
}

func moveNode(ctx context.Context, db QueueDB, from, to, role string, shard Shard, dry bool) ([]WorkItem, error) {
	src, err := NewNode(NodeOptions{DB: db, AgentID: from, Role: role, Shard: shard})
	if err != nil {
		return nil, err
	}
	dst, err := NewNode(NodeOptions{DB: db, AgentID: to, Role: role, Shard: shard})
	if err != nil {
		return nil, err
	}
	copied := map[string]bool{}
	for range leaseAttempts {
		s, etag, err := src.Load(ctx)
		if err != nil {
			return nil, err
		}
		if len(s.WorkItems) == 0 && len(s.Decisions) == 0 && len(s.Facts) == 0 && len(s.Archived) == 0 && s.Goal == "" {
			return nil, nil
		}
		t, at, err := dst.Load(ctx)
		if err != nil {
			return nil, err
		}
		next, err := mergeQueue(t, s, copied)
		if err != nil {
			return nil, err
		}
		if dry {
			return s.WorkItems, nil
		}
		err = dst.Save(ctx, next, at)
		if errors.Is(err, ErrStateMoved) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, w := range s.WorkItems {
			copied[w.ID] = true
		}
		err = db.PutIfMatch(ctx, src.Path(), string(etag), nil)
		if err == nil {
			return s.WorkItems, nil
		}
		if !errors.Is(err, rtdb.ErrPrecondition) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%w: it was written during every attempt to move it", ErrStateMoved)
}

// mergeQueue is dst with src's work in it. An item of src replaces the one this
// same move copied a moment ago (copied). Of a decision, a fact or an archived
// line both carry, dst's stands.
func mergeQueue(dst, src State, copied map[string]bool) (State, error) {
	next, src := dst.Clone(), src.Clone()
	for _, w := range src.WorkItems {
		i := slices.IndexFunc(next.WorkItems, func(o WorkItem) bool { return o.ID == w.ID })
		switch {
		case i < 0:
			next.WorkItems = append(next.WorkItems, w)
		case copied[w.ID] || reflect.DeepEqual(next.WorkItems[i], w):
			next.WorkItems[i] = w
		default:
			return State{}, fmt.Errorf("the item %s is in both queues", safetext.OneLine(w.ID))
		}
	}
	for _, it := range src.Intents {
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
	return next, nil
}
