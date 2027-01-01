// The daemon's side of the health node: the breaker store (BreakerStore) and
// the account of each cycle.

package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// maxNeedsPerson bounds the items listed in the node; the count is not cut.
const maxNeedsPerson = 50

// brief is words from outside as the node keeps them: credentials redacted,
// one short line.
func brief(s string) string { return safetext.Screen(redact.Text(s, nil)) }

// DaemonHealth writes one orchestrator's health node, only while its lease is
// held: a daemon that lost it must not overwrite the new holder's account.
type DaemonHealth struct {
	db    CAS
	id    string
	lease LeaseGuard
	now   ServerNow
}

// NewDaemonHealth builds it.
func NewDaemonHealth(db CAS, agentID string, lease LeaseGuard, now ServerNow) *DaemonHealth {
	return &DaemonHealth{db: db, id: agentID, lease: lease, now: now}
}

var (
	_ BreakerStore = (*DaemonHealth)(nil)
	_ SweepStore   = (*DaemonHealth)(nil)
)

// read is the node as it stands and the ETag a write over it carries. One this
// release cannot decode reads as empty: the daemon owns the node and writes
// over it.
func (d *DaemonHealth) read(ctx context.Context) (h Health, path, etag string, err error) {
	if path, err = HealthPath(d.id); err != nil {
		return Health{}, "", "", err
	}
	var raw json.RawMessage
	etag, found, err := d.db.GetETag(ctx, path, &raw)
	if err != nil || !found || json.Unmarshal(raw, &h) != nil {
		return Health{}, path, etag, err
	}
	return h, path, etag, nil
}

// update is fenced as Node.Save is: the ETag is read before the lease is
// checked, so a holder that took over in between wins the write.
func (d *DaemonHealth) update(ctx context.Context, edit func(*Health)) error {
	h, path, etag, err := d.read(ctx)
	if err != nil {
		return err
	}
	held, err := d.lease.Held(ctx)
	if err != nil {
		return err
	}
	if !held {
		return ErrLeaseLost
	}
	edit(&h)
	return d.db.PutIfMatch(ctx, path, etag, h)
}

// LoadBreakers reads the stored set.
func (d *DaemonHealth) LoadBreakers(ctx context.Context) (BreakerSet, error) {
	h, _, _, err := d.read(ctx)
	return h.Breakers, err
}

// SaveBreakers replaces the stored set.
func (d *DaemonHealth) SaveBreakers(ctx context.Context, set BreakerSet) error {
	return d.update(ctx, func(h *Health) { h.Breakers = set })
}

// LoadSweep reads what the sweep kept.
func (d *DaemonHealth) LoadSweep(ctx context.Context) (Sweep, error) {
	h, _, _, err := d.read(ctx)
	return Sweep{Waiting: h.Waiting, Refused: h.Refused}, err
}

// Cycle writes what one cycle came to. states is every node as the cycle left
// it, or nil when it did not read them all; set the breakers and sweep what the
// sweep keeps, or nil when the stored ones were never read: either way what is
// stored stands.
func (d *DaemonHealth) Cycle(ctx context.Context, cycleErr error, states []State, set BreakerSet, sweep *Sweep) error {
	return d.update(ctx, func(h *Health) {
		switch {
		case cycleErr == nil:
			if at, ok := d.now(); ok {
				h.LastCycle = stamp(at)
			}
			h.LastError = ""
		// Another writer moved the node: the next cycle reads it again.
		case !errors.Is(cycleErr, ErrStateMoved):
			h.LastError = brief(cycleErr.Error())
		}
		if set != nil {
			h.Breakers = set
		}
		if sweep != nil {
			h.Waiting, h.Refused = sweep.Waiting, sweep.Refused
		}
		if states != nil {
			h.Counts, h.NeedsPerson = healthOf(states)
		}
	})
}

// healthOf maps the phases and questions to the node's counts and its list:
// active is a run going or a result waiting to land, and an item needs a person
// when an open question waits on one (the reconciliation's needs_human). A
// blocked item with no question is the reader's to list.
func healthOf(states []State) (c HealthCounts, needs []HealthItem) {
	var items []WorkItem
	for _, s := range states {
		items = append(items, s.WorkItems...)
	}
	for _, w := range items {
		if w.Phase == PhaseRunning || w.Phase == PhaseReview {
			c.Active++
		}
	}
	for _, s := range states {
		for _, it := range s.Intents {
			if it.Kind == IntentLand && it.Outcome == "" {
				c.Landing++
			}
		}
	}
	for _, s := range states {
		for _, q := range s.Decisions {
			if q.Resolved() || q.WaitingOn != OnPerson || RetiredQuestion(q.ID) || strings.HasPrefix(q.ID, DecisionCallID) {
				continue
			}
			id := q.ID
			if i := slices.IndexFunc(items, func(w WorkItem) bool {
				return q.ID == ladderQuestionID(w.ID) || asksAbout(q.ID, s.AgentID, w) || w.RunID != "" && strings.HasPrefix(q.ID, w.RunID+"-")
			}); i >= 0 {
				id = items[i].ID
			}
			needs = append(needs, HealthItem{ID: id, Reason: brief(q.Question), Action: "fugaro orchestrator answer " + safetext.Field(q.ID) + " <answer>"})
		}
	}
	c.NeedsPerson = len(needs)
	return c, needs[:min(len(needs), maxNeedsPerson)]
}

// Known is the set to store, or nil while the stored one was never read.
func (b *Breakers) Known() BreakerSet {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	read := b.Store == nil || b.restored
	b.mu.Unlock()
	if !read {
		return nil
	}
	return b.Snapshot()
}

// Reset makes the next call of an open breaker its probe, for a request made
// since the breaker opened. Each request is applied once.
func (b *Breakers) Reset(req HealthReset) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for name, at := range req.Requested {
		e := b.deps[Dependency(name)]
		// Each side's server clock can read a second or so behind.
		if e == nil || e.State == DepClosed || at.Equal(e.reset) || at.Before(e.openedAt.Add(-2*time.Second)) {
			continue
		}
		// Zero and not now: the server's clock can step back between reads.
		e.reset, e.RetryAt, b.dirty = at, time.Time{}, true
		b.logf("the %s breaker was reset: the next call is a probe", safetext.Field(name))
	}
}
