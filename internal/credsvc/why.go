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
