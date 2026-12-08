package credsvc

// The cause a pause carries: why the credentials service suspended a run, in
// one short closed line a person reads (contract-pause.md, "why"). It is built
// where the credential is marked — the only place the name, the upstream status,
// the error type and the evidence the reset came from are all in hand — and it
// travels beside the action the answer already carries, so a run that is
// suspended says what suspended it and a person reading `fugaro diagnose` does
// not have to open the service's logs.
//
// It names a credential and never a value (F32): the fields are the credential's
// name, the upstream HTTP status, the upstream error type and the reset source,
// and nothing else. The reset source is a closed set — unified-header,
// retry-after, backoff, quota — normalized from the raw evidence the readers in
// forward.go name, so a reader of the why never sees a header name it would have
// to interpret.

import (
	"fmt"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// maxWhyBytes bounds the why on both sides of the wire and in the pause record.
// It is small on purpose: the line `fugaro diagnose` prints is the why under a
// fixed prefix, and the whole line stays well under the ~140 bytes a one-line
// message is held to (CLAUDE.md). A name or an error type that would push past
// it is clipped rather than refused: the why is display text, and a clipped one
// still names the credential it is about.
const maxWhyBytes = 80

// The closed set a why's reset source is drawn from. Every raw source the
// readers below can produce maps onto exactly one of these: a unified reset
// header, a Retry-After, the backed-off case (no reset named), and Vertex's own
// project quota.
const (
	WhySourceUnifiedHeader = "unified-header"
	WhySourceRetryAfter    = "retry-after"
	WhySourceBackoff       = "backoff"
	WhySourceQuota         = "quota"
)

// resetSourceWord normalizes the raw source a reset reader named onto the closed
// set above. source is what usageLimitResetSource or readUsageLimit set — a
// unified header's own name, "Retry-After", "backoff", or "window" for a
// probe — and quota is the Vertex quota evidence, which is its own source
// whatever header carried the refusal. A source this release cannot place is
// reported as backoff, the one the plan already reads as "held with no reset
// named".
func resetSourceWord(source string, quota bool) string {
	if quota {
		return WhySourceQuota
	}
	switch source {
	case "Retry-After":
		return WhySourceRetryAfter
	case "", "backoff", "window":
		return WhySourceBackoff
	}
	for _, name := range usageLimitResetHeaders {
		if source == name {
			return WhySourceUnifiedHeader
		}
	}
	return WhySourceBackoff
}

// usageLimitWhy builds the why for one usage-limit mark: the credential's name,
// the status its upstream answered with, the upstream error type when the body
// named one, and the reset source. It is one line, bounded (maxWhyBytes) and
// sanitized, so it can reach a log line, an answer and a pause record without a
// control character or an unbounded string following it.
func usageLimitWhy(name string, status int, errType, source string, quota bool) string {
	var b strings.Builder
	b.WriteString("usage limit on ")
	b.WriteString(name)
	fmt.Fprintf(&b, " (http %d", status)
	if t := strings.TrimSpace(errType); t != "" {
		b.WriteString(" ")
		b.WriteString(t)
	}
	b.WriteString("; ")
	b.WriteString(resetSourceWord(source, quota))
	b.WriteString(" reset)")
	return clipWhy(safetext.OneLine(b.String()))
}

// heldWhy names the class of the wait a selection answered, read off the mark
// the instant belongs to (until.Earliest): a usage limit whose reset the mark
// carries, or a backoff that reported none. It is the head a cause carries when
// THIS call wrote no mark of its own — the incident's own case, a call that met
// an exhaustion an earlier one had already marked (the pauses of 2026-12-08,
// adb9/d00a/6d17/28a9) — and without it the cause could name the instant and the
// credentials but never what kind of hold stood in the way.
//
// The class is read from the mark rather than recorded beside it. Mark is
// decoded strictly by every release (creds.Mark), so a member added to it would
// be a node a release behind refuses the whole of, and a second node holding the
// same fact would be a copy that can go stale. The mark's state IS the class —
// exhausted is a usage limit, backed_off is a hold with no reset named — and the
// reset is the instant the answer already carries.
//
// A mark of any other state, or one that is absent, answers "": a broken
// credential has no time to wait for and is never in Held, and a reader that
// finds nothing must fall back to the plain head rather than invent a class.
func heldWhy(mark creds.Mark, name string, reset time.Time) string {
	switch mark.State {
	case creds.StateExhausted:
		return "usage limit on " + name + " until " + reset.UTC().Format(time.RFC3339)
	case creds.StateBackedOff:
		return "backoff on " + name + " until " + reset.UTC().Format(time.RFC3339)
	}
	return ""
}

// pauseCause is the cause an exhausted answer carries when no mark of THIS call
// named one.
// A selection answered an exhaustion the state already held — a credential an
// earlier call marked, or a hold that had not lapsed — carries no fresh
// usage-limit evidence, so usageLimitWhy has nothing to build from and the why
// used to be empty. What the answer does have is the instant every source is
// usable again and the credentials the selection tried with the reason each was
// dropped, and this names them: without it neither the run's record nor
// `fugaro diagnose` could say which account ran out or what else was tried
// (the pauses of 2026-12-08, adb9/d00a/6d17/28a9).
//
// The mark's own why wins when there is one: it already names the credential,
// its upstream status and its reset source. The tried list is appended to
// either form when it fits, and the reset instant is never the part that is
// dropped — it is the one field a reader acts on.
func pauseCause(reset time.Time, tried []Tried, why string) string {
	head := why
	if head == "" {
		head = "no credential usable until " + reset.UTC().Format(time.RFC3339)
	}
	names := triedNames(tried)
	if names == "" {
		return clipWhy(safetext.OneLine(head))
	}
	tail := "; tried: " + names
	if len(head)+len(tail) <= maxWhyBytes {
		return safetext.OneLine(head + tail)
	}
	if why == "" {
		// The instant is this head's own and it stays: only the tried tail is
		// clipped, so a cause over the bound still names the reset.
		room := maxWhyBytes - len(head) - len("; tried: ")
		if room <= 0 {
			return clipWhy(safetext.OneLine(head))
		}
		return safetext.OneLine(head + "; tried: " + strings.ToValidUTF8(names[:room], ""))
	}
	return clipWhy(safetext.OneLine(head))
}

// triedNames is the tried list as a cause names it: the credentials' names
// alone, comma-separated, never a value. It is what `tried: bmb, default`
// carries; the operator's log line carries the reason each was dropped beside
// it (triedLine).
func triedNames(tried []Tried) string {
	names := make([]string, 0, len(tried))
	for _, tr := range tried {
		names = append(names, tr.Name)
	}
	return strings.Join(names, ", ")
}

// clipWhy bounds a why to maxWhyBytes on a UTF-8 boundary, so a reader that
// holds the wire to ValidWhy never meets a value the writer refused to bound.
func clipWhy(s string) string {
	if len(s) <= maxWhyBytes {
		return s
	}
	return strings.ToValidUTF8(s[:maxWhyBytes], "")
}

// ValidWhy reports whether why may be carried on an answer or a pause record:
// non-empty, bounded, and one printable line. Both sides of the wire ask it —
// the writer before it renders the member and the reader after it decodes one —
// so a value neither side wrote is not carried into a run's line or a person's
// terminal.
func ValidWhy(why string) bool {
	return why != "" && len(why) <= maxWhyBytes && safetext.OneLine(why) == why
}
