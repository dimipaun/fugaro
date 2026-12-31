// The health node, `orchestrator/<id>/health`, and the reset request beside it
// (docs/orchestrator-reliability/health-node.md).
//
// Both are siblings of the state node, which is near its size cap (R1). Both are
// read leniently: the daemon that writes health, or the CLI that writes a reset,
// may be a release ahead of its reader.

package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// HealthNode and HealthResetNode are the node names under `orchestrator/<id>`.
const (
	HealthNode      = "health"
	HealthResetNode = "health_reset"
)

// Health is what the daemon last said about itself. The text fields can carry
// words from outside (a host's error), so a reader prints them as untrusted.
type Health struct {
	// LastCycle is when the last cycle finished, by the database's clock.
	LastCycle time.Time `json:"last_cycle,omitzero"`
	// Breakers is keyed by dependency.
	Breakers    BreakerSet   `json:"breakers,omitempty"`
	Counts      HealthCounts `json:"counts"`
	NeedsPerson []HealthItem `json:"needs_person,omitempty"`
	LastError   string       `json:"last_error,omitempty"`
	// Refused is a list, not a map: the database reads numeric keys back as an
	// array, and an item's id may be a number.
	Refused []RefusedReissues `json:"refused_reissues,omitempty"`
	// Waiting is the items the sweep times, with what holds each.
	Waiting []WaitingItem `json:"waiting,omitempty"`
}

// BreakerSet is the stored breakers by dependency. Each entry is decoded on its
// own, so one a reader cannot read costs that dependency and no other.
type BreakerSet map[string]BreakerHealth

// UnmarshalJSON drops the entries that do not decode.
func (s *BreakerSet) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = BreakerSet{}
	for dep, v := range raw {
		var b BreakerHealth
		if json.Unmarshal(v, &b) == nil {
			(*s)[dep] = b
		}
	}
	return nil
}

// BreakerHealth is one dependency's breaker: enough to show it and to restore it.
type BreakerHealth struct {
	State          string    `json:"state"`
	Kind           string    `json:"kind,omitempty"`
	OpenedAt       time.Time `json:"opened_at,omitzero"`
	RetryAt        time.Time `json:"retry_at,omitzero"`
	CoolOffSeconds int       `json:"cool_off_seconds,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
	// ResetAt is the last reset request applied, so a restart does not replay it.
	ResetAt time.Time `json:"reset_at,omitzero"`
}

// HealthCounts are the counts of the health line.
type HealthCounts struct {
	Active      int `json:"active"`
	Landing     int `json:"landing"`
	NeedsPerson int `json:"needs_person"`
}

// HealthItem is one item that waits on a person.
type HealthItem struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
	Action string `json:"action,omitempty"`
}

// RefusedReissues counts the re-issues of one item that were refused.
type RefusedReissues struct {
	Item  string `json:"item"`
	Run   string `json:"run,omitempty"`
	Count int    `json:"count"`
	// Cause is what refused it before the run was first told to stop: a launch
	// after that is refused for the stop itself.
	Cause string `json:"cause,omitempty"`
}

// WaitingItem is one item that waits, and since when it has been held or not.
type WaitingItem struct {
	Key   string    `json:"key"`
	Item  string    `json:"item"`
	Run   string    `json:"run,omitempty"`
	State string    `json:"state"`
	Since time.Time `json:"since,omitzero"`
	// HeldBy is what holds it; held work is never overdue.
	HeldBy  string `json:"held_by,omitempty"`
	Overdue bool   `json:"overdue,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// AskSince is a Since that counts a hold only a person may be able to lift.
	AskSince bool `json:"ask_since,omitempty"`
}

// HealthReset asks a running daemon to probe a breaker again: the time each
// dependency was last asked for.
type HealthReset struct {
	Requested map[string]time.Time `json:"requested,omitempty"`
}

// HealthWriter writes the two nodes: the daemon its health, a person a reset.
type HealthWriter interface {
	WriteHealth(ctx context.Context, h Health) error
	RequestReset(ctx context.Context, dependency string) error
}

// HealthPath is `orchestrator/<id>/health`.
func HealthPath(agentID string) (string, error) { return pathOf(agentID, HealthNode) }

// HealthResetPath is `orchestrator/<id>/health_reset`.
func HealthResetPath(agentID string) (string, error) { return pathOf(agentID, HealthResetNode) }

// ReadHealth reads the health node; found is false when none was ever written.
func ReadHealth(ctx context.Context, db Reader, agentID string) (h Health, found bool, err error) {
	path, err := HealthPath(agentID)
	if err != nil {
		return Health{}, false, err
	}
	found, err = db.Get(ctx, path, &h)
	return h, found, err
}

// ReadHealthReset reads the reset requests; an absent node asks for nothing.
func ReadHealthReset(ctx context.Context, db Reader, agentID string) (r HealthReset, err error) {
	path, err := HealthResetPath(agentID)
	if err != nil {
		return HealthReset{}, err
	}
	_, err = db.Get(ctx, path, &r)
	return r, err
}

type healthNodes struct {
	db            CAS
	health, reset string
	now           ServerNow
}

// NewHealthWriter builds the writer of one orchestrator id. It holds no lease: a
// reset is a person's, and the daemon stops on a lost lease before it writes.
func NewHealthWriter(db CAS, agentID string, now ServerNow) (HealthWriter, error) {
	if db == nil || now == nil {
		return nil, errors.New("orchestrator: the health writer needs a store and the server's clock")
	}
	health, err := HealthPath(agentID)
	if err != nil {
		return nil, err
	}
	reset, err := HealthResetPath(agentID)
	if err != nil {
		return nil, err
	}
	return &healthNodes{db: db, health: health, reset: reset, now: now}, nil
}

// WriteHealth replaces the health node.
func (n *healthNodes) WriteHealth(ctx context.Context, h Health) error {
	etag, _, err := n.db.GetETag(ctx, n.health, nil)
	if err != nil {
		return err
	}
	return n.db.PutIfMatch(ctx, n.health, etag, h)
}

// RequestReset adds one dependency to the reset node, keeping the others.
func (n *healthNodes) RequestReset(ctx context.Context, dependency string) error {
	var r HealthReset
	etag, _, err := n.db.GetETag(ctx, n.reset, &r)
	if err != nil {
		return err
	}
	// Read after the GET: the clock is known only once the server has answered.
	at, ok := n.now()
	if !ok {
		return ErrNoServerTime
	}
	if r.Requested == nil {
		r.Requested = map[string]time.Time{}
	}
	r.Requested[dependency] = at
	return n.db.PutIfMatch(ctx, n.reset, etag, r)
}
