package orchestrator

import (
	"context"
	"errors"
	"fmt"

	"github.com/dimipaun/fugaro/internal/safetext"
)

// attemptToContinue is the attempt whose pull request a new attempt of the item
// continues: the newest one of the same spec that ran, when it failed or was
// itself on a pull request. An edited item is other work, and an abandoned
// attempt that named no pull request ran nothing.
func attemptToContinue(s State, itemID string, digest Digest) (Intent, bool) {
	newest, found := Intent{}, false
	for _, it := range s.Intents {
		if IntentItem(it.ID) != itemID || it.SpecDigest != digest || !it.ownRun() || it.Outcome == OutcomeAbandoned && it.PR == 0 {
			continue
		}
		if !found || IntentAttempt(it.ID) > IntentAttempt(newest.ID) {
			newest, found = it, true
		}
	}
	return newest, found && (newest.Outcome == OutcomeFailed || newest.PR != 0)
}

// continuePR names on a new attempt the pull request the failed one left, so
// that it starts as a follow-up there. The attempt stays a fresh one when none
// was left or it is closed. merged reports a retry whose pull request merged:
// its item is done. A person who approved the item again after that asked for
// another run, so that one starts fresh, as it does where the record names a
// pull request that is not the item's.
//
// A pull request that could not be read answers ErrFollowUpBusy before anything
// is committed: the item stays as it is and the next cycle asks again.
func (c *cycle) continuePR(ctx context.Context, a Action) (_ Action, merged bool, err error) {
	if a.Kind != ActionLaunch && a.Kind != ActionRetry {
		return a, false, nil
	}
	w, ok := c.state.Item(a.ItemID)
	it, failed := attemptToContinue(c.state, a.ItemID, a.Digest)
	if !ok || !failed {
		return a, false, nil
	}
	busy := func(err error) (Action, bool, error) {
		return a, false, fmt.Errorf("%w: the last run's pull request could not be read: %w", ErrFollowUpBusy, err)
	}
	pr := it.PR
	if pr == 0 {
		reports, err := c.tick.Runs.Runs(ctx, []string{it.RunID})
		if err != nil {
			return busy(err)
		}
		for _, r := range reports {
			if r.RunID == it.RunID {
				pr = r.PRNumber
			}
		}
		if pr > 0 && c.tick.Merge.Set() {
			err := c.ownPR(ctx, c.state, w, it.RunID, pr)
			if other := (*otherPR)(nil); errors.As(err, &other) {
				if a.Kind == ActionLaunch {
					return a, false, nil
				}
				return a, false, fmt.Errorf("%w: %w Approve the item again to start over", ErrFollowUpBusy, other)
			} else if err != nil {
				return busy(err)
			}
		}
	}
	if pr <= 0 {
		return a, false, nil
	}
	// A daemon with no way to ask the host follows it up: the run checks the
	// pull request itself when it starts.
	if c.tick.Merge.Set() {
		state, err := c.tick.Merge.Reader.State(ctx, w.Repo, pr)
		if err != nil {
			return busy(err)
		}
		switch state {
		case MergeOpen:
		case MergeClosed:
			return a, false, nil
		case MergeMerged:
			return a, a.Kind == ActionRetry, nil
		default:
			return busy(fmt.Errorf("the host answered %q", safetext.OneLine(string(state))))
		}
	}
	a.Spec.PR = pr
	return a, false, nil
}

// finishMerged moves a failed item whose pull request merged to done, as the
// merge read does for one in review. The phase table reaches done from running.
func (c *cycle) finishMerged(ctx context.Context, itemID string) error {
	var ops []Op
	for _, phase := range []Phase{PhaseQueued, PhaseRunning, PhaseDone} {
		ops = append(ops, Op{Op: OpWorkItemUpsert, WorkItem: &WorkItemOp{ID: itemID, Phase: &phase}})
	}
	next, ok, err := c.applyOrCompact(ctx, c.state, Patch{BaseRev: c.state.Rev, Ops: ops}, Actor{Class: Daemon, Now: c.now})
	if err != nil || !ok {
		return err
	}
	if err := c.commit(ctx, next); err != nil {
		return err
	}
	c.rep.Merged++
	return nil
}
