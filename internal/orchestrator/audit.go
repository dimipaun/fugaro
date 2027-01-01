// The audit log: what the daemon decided, appended under its own node (O3,
// D1229, D1230).
//
// v1 is level-triggered (D1229): every tick derives what to do from the state
// and the run view, so nothing replays this log and there is no cursor over
// it. What it is for is the question a level-shaped store cannot answer — what
// did the daemon decide, and when, and what did it tell a person — which is
// why the plan keeps a small append-only log beside the state rather than
// reconstructing one from the diffs of a document.
//
// Two rules make it trustworthy, and both are D1230's. The id is **derived**
// (`<subject>:<transition>`), so a producer's retry is a write to the same key
// rather than a second line. The order is **the server's** (rtdb.ServerNow),
// never a laptop's clock, because writer-minted stamps from two machines are
// not totally ordered and a log whose order depends on which laptop wrote it
// cannot be read as a sequence at all.
//
// Nothing here is a decision: an entry records one, and the state is where the
// effect of one lives. A log this package cannot write is reported to the
// caller, which decides whether the decision stands — the log is evidence, not
// the fence.

package orchestrator

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/safetext"
)

// MaxAuditTextRunes caps one entry's free text. An entry is a line, not a
// document: what a model said goes in the run's own record, and what the
// daemon decided goes here.
const MaxAuditTextRunes = 300

// The transition is the half of an entry's key that has a shape of its own: a
// subject is a work item's, a decision's or a run's name, so the state model's
// own rule is what checks it (idRE, validate.go) — a name is a database key
// there precisely so that a key built from names is one this log can carry.
var auditTransitionRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// PatchDB is the atomic multi-path half of the Realtime Database client. An
// append has no ETag to write under and must not pretend to have one; it is
// separate from CAS so that a writer which only appends does not claim the
// power to replace a node.
type PatchDB interface {
	Patch(ctx context.Context, root string, updates map[string]any) error
}

// Actor is who an entry's change was made by.
const (
	ActorDaemon = "daemon"
	ActorPerson = "person"
	ActorJudge  = "judge"
)

// Entry is one line of the log: what happened to one subject, when the server
// says it happened, and a short line for the person reading it later.
//
// ID and At are derived by Append, never by the caller: the id from the two
// names, the stamp from the server's clock. A caller that set them would be
// minting the two things this log exists to make trustworthy.
type Entry struct {
	ID         string    `json:"id"`
	At         time.Time `json:"at"`
	Subject    string    `json:"subject"`
	Transition string    `json:"transition"`
	Text       string    `json:"text,omitempty"`
	// Actor is empty on a line an earlier release wrote.
	Actor string `json:"actor,omitempty"`
	// RunID is the run a line of the old ladder started (LadderRunLines).
	RunID string `json:"run_id,omitempty"`
}

// EntryID is the derived id of one event: the subject and what happened to it,
// so the same event delivered twice is a write to the same key.
func EntryID(subject, transition string) string { return subject + ":" + transition }

// AuditRead is one orchestrator's log as a read found it: the entries in the
// order the server stamped them, and the cut a positive since resolved to.
//
// Since is the database's own clock's (D1230) — it is the same instant the
// entries below were kept by — and it is zero when the read was asked for the
// whole log. A caller that prints it is showing a fact about the read rather
// than about itself.
type AuditRead struct {
	Entries []Entry
	Since   time.Time
}

// ReadAudit reads one orchestrator's audit log for a reader that appends
// nothing: `fugaro orchestrator events` and the front door's get_events are
// both this read, so the two surfaces cannot come to order or cut the log
// differently.
//
// The log is a map keyed by each entry's derived id, so what a read returns is
// the node's iteration order and never a sequence: the order is read off the
// stamp the server gave each entry, with the derived id breaking a tie between
// two entries stamped in the same second (D1230).
//
// A positive since cuts the log at the server's clock and never this machine's:
// the reader resolves the cut by asking the database for its time, and a
// database that answers without one is ErrNoServerTime rather than a fallback
// to a laptop's clock — a cut taken on a clock the log's stamps did not come
// from would hide or repeat entries at exactly the boundary it is meant to
// draw. The cut is inclusive (an entry stamped exactly at it is kept), because
// it is the instant "one hour ago" names.
func ReadAudit(ctx context.Context, db Reader, agentID string, since time.Duration) (AuditRead, error) {
	path, err := PathAudit(agentID)
	if err != nil {
		return AuditRead{}, err
	}
	var raw map[string]Entry
	if _, err := db.Get(ctx, path, &raw); err != nil {
		return AuditRead{}, err
	}
	entries := make([]Entry, 0, len(raw))
	for _, e := range raw {
		entries = append(entries, e)
	}
	SortEntries(entries)
	if since <= 0 {
		return AuditRead{Entries: entries}, nil
	}
	now, ok := db.ServerNow()
	if !ok {
		return AuditRead{}, ErrNoServerTime
	}
	cut := now.Add(-since).UTC()
	kept := entries[:0]
	for _, e := range entries {
		if !e.At.Before(cut) {
			kept = append(kept, e)
		}
	}
	return AuditRead{Entries: kept, Since: cut}, nil
}

// Logged reports whether the log holds the one event of subject and transition.
func Logged(ctx context.Context, db Reader, agentID, subject, transition string) (bool, error) {
	path, err := PathAudit(agentID)
	if err != nil {
		return false, err
	}
	var e Entry
	_, err = db.Get(ctx, path+"/"+EntryID(subject, transition), &e)
	return e.ID != "", err
}

// SortEntries puts a log in the order it is read in, in place: the server's
// stamp first and the derived id second, so the order is total rather than
// merely stable. Both readers of this log sort the same way, which is why it is
// one function rather than two.
func SortEntries(entries []Entry) {
	slices.SortFunc(entries, func(a, b Entry) int {
		if c := a.At.Compare(b.At); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
}

// Audit is one orchestrator's log.
type Audit struct {
	db   PatchDB
	path string
	now  ServerNow
}

// NewAudit builds the log of one orchestrator id.
func NewAudit(db PatchDB, agentID string, now ServerNow) (*Audit, error) {
	if db == nil {
		return nil, errors.New("orchestrator: an audit log needs a store to be appended to")
	}
	if now == nil {
		return nil, errors.New("orchestrator: an audit log needs the server's clock")
	}
	path, err := PathAudit(agentID)
	if err != nil {
		return nil, err
	}
	return &Audit{db: db, path: path, now: now}, nil
}

// Path returns the log's path, `orchestrator/<id>/audit`.
func (a *Audit) Path() string { return a.path }

// Append writes one entry under its derived id, overwriting that key if it is
// already there — which is the point: a producer that retries the same
// transition writes the same key, so a reader finds one line per event rather
// than one per delivery. The returned entry carries the id and the server
// stamp this append gave it, and the text as it was actually stored.
//
// A retry therefore re-stamps the line with its own server time. The order is
// the server's either way, and the alternative — reading first to keep the
// first stamp — would make an append a read-modify-write on a shared node with
// nothing to serialise it.
//
// The append is one atomic PATCH of one key: an entry is never half written,
// and nothing else in the node is touched.
func (a *Audit) Append(ctx context.Context, e Entry) (Entry, error) {
	written, err := a.AppendAll(ctx, []Entry{e})
	if err != nil {
		return Entry{}, err
	}
	return written[0], nil
}

// AppendAll writes every entry of one batch in a single PATCH of its keys, the
// way Append writes one: the ids and the stamps are derived here, and the batch
// is one remote write rather than one per entry.
//
// A compaction ages out a list that grows with the project's history — a long
// tail of failed items — and leaves one line per item. Appending them one at a
// time would be a write per item on the daemon's cycle, which is the cost a
// rule over a growing list may not have; one PATCH for the batch pays it once
// whatever the tail holds.
//
// Two entries of the same subject and transition are one key, the last of them,
// exactly as two Appends of it would be. The batch is atomic: either every key
// lands or none does.
func (a *Audit) AppendAll(ctx context.Context, entries []Entry) ([]Entry, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	for _, e := range entries {
		if err := a.check(e); err != nil {
			return nil, err
		}
	}
	at, ok := a.now()
	if !ok {
		return nil, ErrNoServerTime
	}
	written := make([]Entry, 0, len(entries))
	updates := make(map[string]any, len(entries))
	for _, e := range entries {
		e.ID = EntryID(e.Subject, e.Transition)
		e.At = stamp(at)
		if e.Actor == "" {
			e.Actor = ActorDaemon
		}
		e.Text = cleanLine(e.Text, MaxAuditTextRunes)
		updates[e.ID] = e
		written = append(written, e)
	}
	if err := a.db.Patch(ctx, a.path, updates); err != nil {
		return nil, err
	}
	return written, nil
}

// itemSeen is what a change is read against. It is a copy, because a caller
// may edit a loaded state in place.
type itemSeen struct {
	phase      Phase
	attempts   int
	note       string
	approvedAt time.Time
}

func seenItems(s State) map[string]itemSeen {
	m := make(map[string]itemSeen, len(s.WorkItems))
	for _, w := range s.WorkItems {
		it := itemSeen{phase: w.Phase, attempts: w.Attempts, note: w.Note}
		if w.Approved != nil {
			it.approvedAt = w.Approved.At
		}
		m[w.ID] = it
	}
	return m
}

// ChangeEntries is the lines one write of a node owes the log: one per item
// whose phase changed, one per new approval and one per unfinished item
// archived. node is the written node's path.
func ChangeEntries(node string, prev, next State, actor string) []Entry {
	return changeEntries(node, seenItems(prev), next, actor)
}

// The transition carries the attempt and the revision, so the same change made
// twice is two lines: an item may be blocked twice within one attempt. It
// carries the node too: two plans may each hold a T1 at one revision.
func changeEntries(node string, prev map[string]itemSeen, next State, actor string) []Entry {
	var out []Entry
	sum := sha256.Sum256([]byte(node))
	add := func(w WorkItem, what, text string) {
		out = append(out, Entry{Subject: w.ID, Actor: actor, Text: text,
			Transition: fmt.Sprintf("%s-a%d-r%d-%x", what, w.Attempts, next.Rev, sum[:3])})
	}
	// An archived item has left the work list, and with it the change that
	// finished it (a cancel in the same patch).
	for _, x := range next.Archived {
		was, existed := prev[x.ID]
		if existed && !was.phase.Done() && !slices.ContainsFunc(next.WorkItems, func(w WorkItem) bool { return w.ID == x.ID }) {
			add(WorkItem{ID: x.ID, Attempts: was.attempts}, "archived", string(was.phase)+" -> archived: "+x.Outcome)
		}
	}
	for _, w := range next.WorkItems {
		was, existed := prev[w.ID]
		if w.Approved != nil && !w.Approved.At.Equal(was.approvedAt) {
			add(w, "approved", "approved by "+w.Approved.By)
		}
		if w.Approved == nil && !was.approvedAt.IsZero() && w.Phase == was.phase && actor == ActorPerson {
			add(w, "unapproved", "no longer approved")
		}
		// A new queued item is filed, not moved; an adopted one starts further on.
		if w.Phase == was.phase || (!existed && w.Phase == PhaseQueued) {
			continue
		}
		text := "new -> " + string(w.Phase)
		if existed {
			text = string(was.phase) + " -> " + string(w.Phase)
		}
		switch {
		case w.Note != "" && w.Note != was.note:
			text += ": " + w.Note
		case w.RunID != "":
			text += ": run " + w.RunID
		}
		add(w, string(w.Phase), text)
	}
	return out
}

// check is the shape both writes hold an entry to before it reaches the log: a
// subject and a transition that are each a name, so the derived id they build
// is a key the node can carry.
func (a *Audit) check(e Entry) error {
	if !idRE.MatchString(e.Subject) {
		return fmt.Errorf("%w: the audit subject %q is not a name", ErrInvalid, safetext.OneLine(e.Subject))
	}
	if !auditTransitionRE.MatchString(e.Transition) {
		return fmt.Errorf("%w: the transition %q is not a name", ErrInvalid, safetext.OneLine(e.Transition))
	}
	return nil
}
