// The release bump's trigger (R6 of docs/prerelease-wait).

package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// followUpBusyLimit is how long a bump, or a retry on its pull request, may
// wait to start before its item is blocked (D4954).
const followUpBusyLimit = 24 * time.Hour

// openBump is the item's open intent when it is a bump.
func openBump(s State, itemID string) (Intent, bool) {
	it, ok := openIntentOf(s, itemID)
	return it, ok && it.isBump()
}

// waitingBumps is how many open bumps have no run started: they wait, and hold
// none of max_running (D4954).
func waitingBumps(view RunView, states ...State) int {
	n := 0
	for _, s := range states {
		for _, it := range s.Intents {
			if it.Outcome == "" && it.isBump() && !view.Run(it.RunID).Started {
				n++
			}
		}
	}
	return n
}

// bumpDue reports whether w is to be bumped now: in review, every upstream it
// takes a publication from done, nothing going for it and no bump done.
func bumpDue(s State, w WorkItem, now time.Time) bool {
	if w.Phase != PhaseReview || len(w.PublicationsFrom) == 0 || s.Holds(w.ID) {
		return false
	}
	if b := w.Bump; b != nil && (b.Done || b.NextAt > now.Unix()) {
		return false
	}
	if _, open := openIntentOf(s, w.ID); open {
		return false
	}
	for _, entry := range w.PublicationsFrom {
		id, _, _ := strings.Cut(entry, ":")
		if up, ok := s.Item(id); !ok || up.Phase != PhaseDone {
			return false
		}
	}
	at, ok := ladderCoveredAt(w)
	if !ok {
		return false
	}
	covered, ok := ladderCoveredDigest(s, w, at)
	return ok && covered == SpecDigest(w)
}

// bumps is the bound node's bumps, after what the plan already holds: planned
// is the cycle's tally, and each one takes a slot of it. An item is offered
// once a cycle, however often the node is planned.
func (c *cycle) bumps(ctx context.Context, d Starter, view RunView, planned int) ([]Action, int, error) {
	if d.FollowUp == nil || d.Upstream == nil || c.tick.Caps.KillSwitch || c.paused || OverCap(c.state) {
		return nil, planned, nil
	}
	var due []WorkItem
	var runs []string
	for _, w := range planOrder(c.state, view) {
		if bumpDue(c.state, w, c.now) && c.tick.Caps.notMine(w) == "" && !c.offered[claimKey(c.state.AgentID, w)] && !c.unreadable[w.Repo] {
			due = append(due, w)
			runs = append(runs, w.RunID)
		}
	}
	if len(due) == 0 {
		return nil, planned, nil
	}
	// The pull request is the one the item's own run opened, as the merge read
	// finds it.
	reports, err := c.tick.Runs.Runs(ctx, runs)
	if err != nil {
		return nil, planned, err
	}
	prs := map[string]int{}
	for _, r := range reports {
		prs[r.RunID] = r.PRNumber
	}
	var actions []Action
	for _, w := range due {
		if prs[w.RunID] <= 0 || !c.counts.Room(c.tick.Caps, planned) {
			continue
		}
		if err := c.ownPR(ctx, c.state, w, w.RunID, prs[w.RunID]); err != nil {
			c.rep.PinErr = errors.Join(c.rep.PinErr, fmt.Errorf("item %q: %w", safetext.OneLine(w.ID), err))
			continue
		}
		if c.offered == nil {
			c.offered = map[string]bool{}
		}
		c.offered[claimKey(c.state.AgentID, w)] = true
		spec, err := d.bumpSpec(ctx, c.state, w, prs[w.RunID])
		var unreadable *RepoUnavailable
		if errors.As(err, &unreadable) {
			c.skipUnreadableRepo(err)
			continue
		}
		if err != nil {
			c.rep.PinErr = errors.Join(c.rep.PinErr, fmt.Errorf("%w: item %q: %w", ErrContextPin, safetext.OneLine(w.ID), err))
			continue
		}
		at, _ := ladderCoveredAt(w)
		attempt := attemptsCommitted(c.state, w.ID) + 1
		actions = append(actions, Action{
			Kind: ActionBump, ItemID: w.ID, IntentID: IntentID(w.ID, attempt), Attempt: attempt,
			Spec: spec, Digest: SpecDigest(w), ApprovalAt: at,
		})
		planned++
	}
	return actions, planned, nil
}

// bumpSpec is what a bump's intent records: the item's pins as a launch reads
// them now, each upstream bare in the context so the run can read its
// `released` command, and every input named for replacement.
func (d Starter) bumpSpec(ctx context.Context, s State, w WorkItem, pr int) (Spec, error) {
	entries, inputs, err := d.pins(ctx, s, w)
	if err != nil {
		return Spec{}, err
	}
	// What the item's own run was launched with is what its pull request pins,
	// whatever the upstream published since.
	for _, it := range s.Intents {
		if it.RunID != w.RunID {
			continue
		}
		for _, was := range it.PublicationInputs {
			for i, in := range inputs {
				if was.Name == in.Name && strings.EqualFold(was.Repo, in.Repo) {
					inputs[i] = was
				}
			}
		}
	}
	spec := SpecOf(w)
	spec.PR, spec.PublicationInputs = pr, inputs
	for _, in := range inputs {
		spec.ReleaseBump = append(spec.ReleaseBump, ReleaseBump{Name: in.Name})
		i := slices.IndexFunc(entries, func(e string) bool {
			repo, _, _ := strings.Cut(e, "@")
			return strings.EqualFold(repo, in.Repo)
		})
		if i < 0 {
			entries = append(entries, in.Repo)
		} else {
			entries[i] = in.Repo
		}
	}
	if len(entries) > task.MaxContextRepos {
		return Spec{}, fmt.Errorf("a bump reads its upstreams in context, which holds %d repositories; take one out of the item's context", task.MaxContextRepos)
	}
	spec.Context = entries
	return spec, nil
}

// waitedSince is where a wait on repo's launches starts counting: start, or the
// end of a later hold, so that time on hold counts towards no limit.
func waitedSince(clearSince func(string) time.Time, start time.Time, repo string) time.Time {
	if clearSince != nil {
		if at := clearSince(repo); at.After(start) {
			return at
		}
	}
	return start
}
