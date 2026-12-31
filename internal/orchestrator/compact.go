// Compaction: the deterministic way out of a node that has grown past its size
// target.
//
// A node over MaxStateBytes refuses the write that would grow it, with one
// exception: Apply admits the fold's own write over the cap (foldWrite), which
// is the write that ends an attempt and makes its item terminal — so a fold
// lands on such a node whether it records an outcome or merely moves the item,
// and the write that adds anything the document does not already carry — a new
// item, a plan edge, the next attempt, a fact, a question of its own — is
// refused while there is no room (O6's own plan answers "no room" on the way
// in). Retention knows what is droppable, but its only caller is inside Retain,
// which the loop never calls, and dropLapsedWorkspaceQuestions runs only where
// the next breaker question is raised. A node whose work list is a tail of
// terminal items nothing awaits is therefore one the loop can fold over but
// never move: the work it holds cannot be replaced while the node is full.
//
// Compact is that way out, and it is the same drops the rest of the package
// already knows, in the order each loss costs, stopping the moment the node is
// back under CompactTarget. It is a pure function of the state and the server
// time, so the daemon's tick and a person's command compute the same document
// and the one op that writes it (OpCompact, patch.go) can carry nothing: the
// caller asks for a compaction and this computes it.
package orchestrator

import (
	"fmt"
	"strings"
	"time"
)

// CompactTarget is the size a compaction brings a node under. It is three
// quarters of MaxStateBytes, so it sits below the cap and a compacted node has
// room to grow again before the next compaction, and it is deliberately not
// zero: a compaction that chased the last byte would drop facts a live reader
// needs for no reason, and the next tick's writes would put it back over.
const CompactTarget = 24 << 10

// CompactDrop is one kind of history a compaction dropped, and how many entries
// of it went. The kinds are the state's own sections — the work list, the
// decisions, the facts, the intents and the archive — so a reader of the audit
// line or the report can name what left without this package inventing a second
// vocabulary.
type CompactDrop struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

// compactKinds is the order a report lists the drops in, and the order the
// sections stand in the document: stable, so two compactions of one node write
// one line.
var compactKinds = []string{"decisions", "items", "intents", "facts", "archived"}

// CompactReport is what one compaction dropped and what it cost: the bytes
// before and after, whether the node reached CompactTarget, the drops by kind,
// and the items it aged out of the live work list. Reached is false when even
// dropping everything droppable left the node over target — a node whose work
// in flight, open questions, protected intents and items inside their grace are
// themselves past the target — which is the fail-closed answer and not an
// error: the compaction still drops what it can.
type CompactReport struct {
	Before  int           `json:"before"`
	After   int           `json:"after"`
	Reached bool          `json:"reached"`
	Dropped []CompactDrop `json:"dropped,omitempty"`
	Aged    []AgedItem    `json:"aged,omitempty"`
	// Section is the section holding the most bytes of a node the compaction
	// could not bring under target, so `reached: false` comes with where the
	// room has to come from rather than only that there is none. It is empty
	// when the node reached the target.
	Section string `json:"section,omitempty"`
}

// AgedItem is one item a compaction aged out of the live work list: what it
// was, the run that last worked it, and the phase it stopped in. The report
// keeps it so the daemon can write the one audit line that leaves the item
// findable in `fugaro orchestrator events` after the work list has forgotten
// it, which is the promise the aging rule makes a person.
type AgedItem struct {
	ID      string `json:"id"`
	RunID   string `json:"run,omitempty"`
	Outcome string `json:"outcome"`
}

// Compact returns s with its history aged out until the node is under
// CompactTarget, and the report of what it dropped.
//
// The order is the one thing that matters, and it is the order each loss costs:
//
//  1. the lapsed workspace-pause decisions a breaker no longer reads, which are
//     inert by construction (dropLapsedWorkspaceQuestions);
//  2. the four retention passes, each of which only fires once its own section
//     is over its cap (retainDecisions, retainItems, retainFacts, retainIntents);
//  3. shrink, one step at a time, because each step is a loss and the loop
//     should stop at the first state that fits (shrinkOne).
//
// Nothing here drops what neither rule ever drops: an open decision a person
// still owes an answer to, an item something still waits on — a running or
// blocked one, one a dependent names, one whose own last move is inside
// TerminalGrace (a review item: inside ReviewIdle) — a protected intent, a resolved decision inside the call-count
// day, and the goal. An item a standing approval or the ladder's ledger holds
// past its grace is dropped by the shrink step when the node needs the room,
// rather than keeping the node over target for the rest of the retention
// (agedOutForRoom), an approved retry after everything else. A node that carries nothing but the list above stays over
// target, and Report.Reached says so rather than the loop dropping work a run
// needs.
//
// unreferenced is the review items nothing outside s depends on (Actor); s
// alone cannot say, so with none given every review item stays.
func Compact(s State, now time.Time, unreferenced ...string) (State, CompactReport) {
	rep := CompactReport{Before: stateBytes(s)}
	if rep.Before <= CompactTarget {
		rep.After = rep.Before
		rep.Reached = true
		return s, rep
	}
	orig := s
	s = s.Clone()
	dropped := map[string]int{}
	record := func(kind string, n int) {
		if n > 0 {
			dropped[kind] += n
		}
	}

	n := len(s.Decisions)
	s = dropLapsedWorkspaceQuestions(s, now)
	record("decisions", n-len(s.Decisions))
	if stateBytes(s) <= CompactTarget {
		return compacted(orig, s, rep, dropped)
	}

	n = len(s.Decisions)
	s.Decisions = retainDecisions(s.Decisions, now)
	record("decisions", n-len(s.Decisions))
	if stateBytes(s) <= CompactTarget {
		return compacted(orig, s, rep, dropped)
	}

	n = len(s.WorkItems)
	var archived int
	s.WorkItems, s.Archived, archived = retainItems(s, now)
	record("items", n-len(s.WorkItems))
	record("archived", archived)
	if stateBytes(s) <= CompactTarget {
		return compacted(orig, s, rep, dropped)
	}

	n = len(s.Facts)
	s.Facts = retainFacts(s.Facts)
	record("facts", n-len(s.Facts))
	if stateBytes(s) <= CompactTarget {
		return compacted(orig, s, rep, dropped)
	}

	n = len(s.Intents)
	s.Intents = retainIntents(s, now)
	record("intents", n-len(s.Intents))
	if stateBytes(s) <= CompactTarget {
		return compacted(orig, s, rep, dropped)
	}

	for stateBytes(s) > CompactTarget {
		kind, ok := shrinkOne(&s, now, unreferenced...)
		if !ok {
			break
		}
		record(kind, 1)
	}
	return compacted(orig, s, rep, dropped)
}

// compacted fills the report's tail: the size it ended at, whether that is
// under the target, and the drops in the package's own order.
func compacted(orig, s State, rep CompactReport, dropped map[string]int) (State, CompactReport) {
	if len(dropped) == 0 {
		// Nothing was droppable: the node is returned exactly as it came in, so
		// a compaction of a node it cannot shrink is a byte-for-byte no-op
		// rather than a rewrite that happens to leave the same sections behind.
		// Clone alone would have moved the bytes — it writes a nil slice as []
		// where the document it read said null, two bytes a slice — and a write
		// that lands no drop should not be a write at all. The op that writes it
		// (OpCompact) is admitted over target only when it strictly shrinks, and
		// this is what keeps that fence honest.
		rep.After = rep.Before
		rep.Reached = rep.Before <= CompactTarget
		if !rep.Reached {
			rep.Section = BiggestSection(orig).Name
		}
		return orig, rep
	}
	rep.After = stateBytes(s)
	rep.Reached = rep.After <= CompactTarget
	if !rep.Reached {
		rep.Section = BiggestSection(s).Name
	}
	for _, kind := range compactKinds {
		if n := dropped[kind]; n > 0 {
			rep.Dropped = append(rep.Dropped, CompactDrop{Kind: kind, Count: n})
		}
	}
	if dropped["items"] > 0 {
		rep.Aged = agedBetween(orig.WorkItems, s.WorkItems)
	}
	return s, rep
}

// agedBetween is the items the compaction took out of the work list, in the
// order they stood in it, so the report names them and the audit can record
// each one. It is a diff rather than a by-product of the passes because both
// the retention pass and the shrink step drop items, and only the list they
// left behind says which.
func agedBetween(before, after []WorkItem) []AgedItem {
	kept := make(map[string]struct{}, len(after))
	for _, w := range after {
		kept[w.ID] = struct{}{}
	}
	var aged []AgedItem
	for _, w := range before {
		if _, ok := kept[w.ID]; ok {
			continue
		}
		aged = append(aged, AgedItem{ID: w.ID, RunID: w.RunID, Outcome: string(w.Phase)})
	}
	return aged
}

// AgedTransition is the audit log's transition for one item a compaction aged
// out of the live work list. The item's own name is the subject, so the derived
// id (EntryID) is one key per item: a person finds the item in
// `fugaro orchestrator events` after the work list has forgotten it.
const AgedTransition = "aged-out"

// AgedEntries is the audit entries one compaction's aged-out items leave: one
// line per item, naming the item, the run that last worked it and the phase it
// stopped in, so a person reading the log can still account for every item the
// live list no longer carries.
func (r CompactReport) AgedEntries() []Entry {
	entries := make([]Entry, 0, len(r.Aged))
	for _, a := range r.Aged {
		text := fmt.Sprintf("%s aged out of the work list: %s, run %s", a.ID, a.Outcome, a.RunID)
		if a.RunID == "" {
			text = fmt.Sprintf("%s aged out of the work list: %s", a.ID, a.Outcome)
		}
		entries = append(entries, Entry{Subject: a.ID, Transition: AgedTransition, Text: text})
	}
	return entries
}

// compactTransition is the audit line's transition prefix for a compaction; the
// revision the write landed at goes after it (CompactTransition). The subject is
// the state node's own name, so the derived id is one key per compaction rather
// than one key for them all.
const compactTransition = "compacted"

// CompactTransition is the audit log's transition for one compaction, and the
// half of the entry's derived id (state:compacted-<rev>, D1229) that makes the
// line unique to the write: without the revision every compaction after the
// first would overwrite one key, so the log would keep one line in total rather
// than one per compaction. The daemon and the person's own
// `fugaro orchestrator compact` share it, so the two write the same line for the
// same compaction.
func CompactTransition(rev int64) string { return fmt.Sprintf("%s-%d", compactTransition, rev) }

// Text is the report as one line for a person or an audit entry: what was
// dropped, by kind and count, and the bytes it freed. An empty report is the
// same line a caller prints when there is nothing to compact.
func (r CompactReport) Text() string {
	if len(r.Dropped) == 0 {
		return fmt.Sprintf("nothing to compact: %d bytes, the compact target is %d", r.After, CompactTarget)
	}
	parts := make([]string, 0, len(r.Dropped))
	for _, d := range r.Dropped {
		parts = append(parts, fmt.Sprintf("%s %d", d.Kind, d.Count))
	}
	return fmt.Sprintf("dropped %s; %d -> %d bytes", strings.Join(parts, ", "), r.Before, r.After)
}
