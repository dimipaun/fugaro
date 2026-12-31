// Package safetext makes strings from untrusted sources (the job's objects,
// the budget database) safe to print on a terminal: escape sequences are
// dropped, other controls, bidi and zero-width characters become "?".
package safetext

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// OneLine is s made safe for one line of a terminal: ESC, CSI, OSC, DCS,
// SOS, PM and APC sequences (7- and 8-bit) are dropped, and every other C0
// control but tab, DEL, C1 control, bidi control, zero-width character,
// invalid UTF-8 byte and newline becomes "?".
func OneLine(s string) string { return Text(s, false) }

// MultiLine is like OneLine but keeps newlines, and emoji whole (joinsEmoji).
func MultiLine(s string) string { return Text(s, true) }

// Text implements OneLine and MultiLine.
func Text(s string, keepNewlines bool) string { return text(s, keepNewlines, true, true, true) }

// TableCell is OneLine for a value that will sit in one cell of a
// tabwriter table, such as an account or recipe name read back from a
// run's own result.json: a literal tab there would open a new column
// instead of staying in the cell, so, unlike OneLine, it is escaped ("?")
// too. Everything else OneLine already escapes (ESC/CSI/OSC sequences,
// bidi and zero-width characters, the line/paragraph separators, newline)
// is escaped here the same way.
func TableCell(s string) string { return text(s, false, false, true, true) }

// Strip is s as typed or pasted input: what OneLine would replace is dropped
// instead of marked, and so are tabs and the Unicode line separators, so the
// result is one run of printable characters.
func Strip(s string) string {
	s = text(s, false, true, false, true)
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == 0x2028 || r == 0x2029 {
			return -1
		}
		return r
	}, s)
}

// Clip is s cut to at most n runes (no marker).
func Clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:max(n, 0)])
}

// JSONText is the text of a JSON document with the characters a JSON encoder
// writes raw and a reader would obey replaced by "?" — and nothing else.
//
// It is Text's character rule without Text's sequence rule, and that is the
// whole difference. A JSON encoder writes a control as an escape (\u001b), so
// the bytes a terminal pass takes for an introducer are here the document's
// own: a C1 control arrives as itself, because encoding/json escapes the C0
// range and not the C1 one, and the bytes after it are the quote that ends the
// string it sat in, the comma after it and the brace after that — which
// skipCSI would consume as parameters and a final byte, answering text that is
// not JSON at all. What this does replace is everything else Text marks: C1
// controls, bidi controls, zero-width characters and the rest of spoofing's
// set, but for what holds an emoji together (joinsEmoji). None of them is structural in a JSON document — every structural byte is
// ASCII — so replacing one leaves the document whole, which is the only promise
// a pass over a document can make.
func JSONText(s string) string { return text(s, true, true, true, false) }

// text implements Text, TableCell, Strip and JSONText; repl says whether a
// rejected character leaves a "?" (Text, TableCell) or nothing (Strip);
// keepTab exempts a literal tab from escaping (Text's behavior) or not
// (TableCell's, where a tab must not open a new column of its own); and
// sequences says whether an introducer takes the bytes after it with it
// (Text's rule, for a string a terminal is being fed) or is itself all that
// goes (JSONText's, for text whose bytes are structure).
func text(s string, keepNewlines, keepTab, repl, sequences bool) string {
	mark := func(b *strings.Builder) {
		if repl {
			b.WriteByte('?')
		}
	}
	clean := true
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 && (c != '\t' || !keepTab) && (c != '\n' || !keepNewlines) || c >= 0x7f {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size <= 1:
			mark(&b)
			i += max(size, 1)
		case sequences && r == 0x1b: // ESC
			i = skipEscape(s, i+1)
		case sequences && r == 0x9b: // 8-bit CSI
			i = skipCSI(s, i+size)
		case sequences && (r == 0x9d || r == 0x90 || r == 0x98 || r == 0x9e || r == 0x9f): // 8-bit OSC, DCS, SOS, PM, APC
			i = skipString(s, i+size)
		case (r == '\t' && keepTab) || (r == '\n' && keepNewlines):
			b.WriteRune(r)
			i += size
		case keepNewlines && joinsEmoji(s, i, size):
			b.WriteString(s[i : i+size])
			i += size
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || spoofing(r):
			mark(&b)
			i += size
		default:
			b.WriteString(s[i : i+size])
			i += size
		}
	}
	return b.String()
}

// joinsEmoji reports whether the character at s[i:i+size] is part of an emoji: one
// emoji selector (U+FE0F) right after a symbol or inside a keycap, or the joiner
// between two emoji. Anywhere else, and in a row, the two can hide text
// (spoofing). What still becomes "?": the selector after punctuation (‼ ⁉ 〰),
// every other selector, and the tags of a regional flag.
func joinsEmoji(s string, i, size int) bool {
	const joiner, selector = "\u200d", "\ufe0f"
	before, c, after := s[:i], s[i:i+size], s[i+size:]
	if c == joiner {
		next, _ := utf8.DecodeRuneInString(after)
		if !emoji(next) {
			return false
		}
		before = strings.TrimSuffix(before, selector)
	} else if c != selector {
		return false
	}
	prev, _ := utf8.DecodeLastRuneInString(before)
	if c == selector {
		return symbol(prev) || strings.HasPrefix(after, "\u20e3") && strings.ContainsRune("0123456789#*", prev)
	}
	return emoji(prev)
}

// symbol reports whether r may have an emoji form. ℹ is a letter to Unicode, and
// some arrows are mathematics.
func symbol(r rune) bool {
	return emoji(r) || unicode.Is(unicode.So, r) || r == 0x2139 || r >= 0x2190 && r <= 0x21ff || r >= 0x2900 && r <= 0x297f
}

// emoji reports whether r is in one of the blocks joined emoji are made of.
func emoji(r rune) bool {
	return r == 0x2194 || r == 0x2195 || r >= 0x2600 && r <= 0x27bf || r == 0x2b1b || r >= 0x1f300 && r <= 0x1faff
}

// spoofing reports whether r is a bidi control or a zero-width character.
// Neither rewrites the screen, but both let text read differently from
// what it is: a PR URL or a reason reordered or split by something the
// operator can't see.
func spoofing(r rune) bool {
	switch {
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069: // embeddings, overrides, isolates
		return true
	case r == 0x200e || r == 0x200f || r == 0x061c: // LRM, RLM, ALM
		return true
	case r == 0x2028 || r == 0x2029: // LINE SEPARATOR, PARAGRAPH SEPARATOR: some terminals break a line here too
		return true
	case r >= 0x200b && r <= 0x200d, r == 0x2060, r == 0xfeff: // zero-width space, non-joiner, joiner; word joiner; BOM
		return true
	case r == 0x00ad, r == 0x034f, r == 0x061c, r == 0x115f || r == 0x1160, r == 0x17b4 || r == 0x17b5, r == 0x180e,
		r >= 0x2061 && r <= 0x2064, r == 0x3164, r == 0xffa0: // soft hyphen, grapheme joiner, Hangul fillers, invisible operators
		return true
	case r >= 0xfe00 && r <= 0xfe0f, r >= 0xe0100 && r <= 0xe01ef: // variation selectors
		return true
	case r >= 0xe0000 && r <= 0xe007f: // tag characters (invisible ASCII smuggling)
		return true
	}
	return false
}

// skipEscape returns the index just past the escape sequence whose ESC
// ended at i.
func skipEscape(s string, i int) int {
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '[':
		return skipCSI(s, i+1)
	case ']', 'P', 'X', '^', '_': // OSC, DCS, SOS, PM, APC: strings ended by ST or BEL
		return skipString(s, i+1)
	}
	// Other escapes: optional intermediates (0x20-0x2f), then one final byte.
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
		i++
	}
	if i < len(s) && s[i] >= 0x30 && s[i] <= 0x7e {
		i++
	}
	return i
}

// skipCSI returns the index past a CSI sequence's parameters (0x30-0x3f),
// intermediates (0x20-0x2f) and final byte (0x40-0x7e), starting at i.
func skipCSI(s string, i int) int {
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x3f {
		i++
	}
	if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
		i++
	}
	return i
}

// skipString returns the index past a control string starting at i: up to
// and including BEL, ESC \ or the 8-bit ST, or the end of s.
func skipString(s string, i int) int {
	for i < len(s) {
		switch {
		case s[i] == 0x07:
			return i + 1
		case s[i] == 0x1b:
			if i+1 < len(s) && s[i+1] == '\\' {
				return i + 2
			}
			return i + 1
		case strings.HasPrefix(s[i:], "\u009c"):
			return i + len("\u009c")
		}
		i++
	}
	return i
}

// FieldMax is the most runes Field keeps of one untrusted value.
const FieldMax = 512

// Field is one untrusted value — an address out of a plan, a rule's or an
// API's own words, an address someone passed on a command line — made fit to
// be interpolated into a line of this program's own that a person, or the
// coding agent a refusal is aimed at, reads. Every whitespace character, the
// Unicode line and paragraph separators and NEL included, becomes a space;
// everything Strip drops is dropped (C0 and C1 controls, escape sequences,
// bidi controls, zero-width and other format characters, invalid UTF-8);
// runs of spaces collapse to one; and the result is cut to FieldMax runes,
// ending in "…" when it was cut, so no value can push the text it sits in out
// of sight.
//
// A value that is already one plain line of printable text, under the cap, is
// returned unchanged, so an ordinary address reads exactly as it did.
func Field(s string) string {
	s = fieldRewrite(s)
	if utf8.RuneCountInString(s) > FieldMax {
		s = Clip(s, FieldMax-1) + "…"
	}
	return s
}

// ScreenMax is the longest line this program prints to a person: CLAUDE.md's
// laconic rule. Field's FieldMax is the bound for the log and --json, which
// keep the whole text.
const ScreenMax = 140

// Screen is a whole line of this program's own, built from untrusted values,
// made fit for the screen: Field's rewrites, cut to ScreenMax runes ending in
// "…". Cut the values before building a line whose tail (a command) must
// survive; this is the bound for what is left.
func Screen(s string) string {
	s = fieldRewrite(s)
	if utf8.RuneCountInString(s) > ScreenMax {
		s = Clip(s, ScreenMax-1) + "…"
	}
	return s
}

// FieldUncut is Field's rewrites without Field's length bound: the same
// whitespace mapping, the same dropped controls, escape sequences, bidi and
// zero-width characters and invalid bytes, and the same collapsed runs of
// spaces — and no cut, so the result is as long as its value.
//
// It is for a value whose READER must get it back exactly: the identity an
// owner's delete list records (tf.RemovalIdentity.String), which a refusal
// prints for that owner to paste back into `fugaro allow-delete`. That
// identity is escaped by its own encoder so that Field can change nothing in
// it, and a cut is the one thing escaping cannot prevent — but a cut identity
// is worse than a long one: the text a refusal prints is the text an entry
// must hold, so a value cut to FieldMax would send its reader to record an
// approval that matches nothing, and every later apply would refuse the same
// removal with the same sentence. A caller that prints through this function
// therefore bounds what it prints some other way, and names that bound at the
// call: the value itself (an identity longer than the encoder prints is refused
// rather than printed — tf.RemovalIdentityPrintMax), the number of values
// (FieldList), or the length of the whole line the value is carried in
// (internal/managed's refusalWhyMax, which is the removal rules' own parts
// bounded, and which a why past it is cut against with Field).
//
// Everything Field's doc says about a value's own characters holds here too.
func FieldUncut(s string) string { return fieldRewrite(s) }

// fieldRewrite is what Field and FieldUncut share: the value one plain line of
// printable text, with no bound of its own.
func fieldRewrite(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == 0x85 || r == 0x2028 || r == 0x2029 || unicode.IsSpace(r):
			return ' '
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	return strings.Join(strings.Fields(Strip(s)), " ")
}

// FieldListMax is how many entries of a list of untrusted values a listing
// this program prints shows before it counts the rest instead.
const FieldListMax = 20

// FieldList is a list of untrusted values — the addresses an owner's own
// object approves, the addresses a session's own command line named — as a
// listing fit to print: the first FieldListMax entries, each one Field, and
// the number of entries left out.
//
// Both bounds are needed and neither is enough. Field bounds one entry, so no
// entry can add a line, a control or a screenful of its own; the cap bounds
// the count, because a list is as long as whoever wrote it made it — the
// object in the bucket holds as many addresses as it was written with, and a
// command line holds as many arguments as the session passed — and a listing
// that grew with its input would push this program's own words off the screen.
//
// The count is the honest half: a caller prints the entries it was given and
// says how many it did not print (FieldListNote), because a listing that
// silently stopped at twenty would read as a list of twenty, and the whole
// list is what its reader acts on.
func FieldList(items []string) (shown []string, omitted int) {
	if len(items) > FieldListMax {
		omitted = len(items) - FieldListMax
	} else {
		omitted = 0
	}
	shown = make([]string, 0, min(len(items), FieldListMax))
	for i, v := range items {
		if i == FieldListMax {
			break
		}
		shown = append(shown, Field(v))
	}
	return shown, omitted
}

// FieldListNote is what a caller prints after a FieldList listing when entries
// were left out: this program's own words and never the values', so it says
// how many are not shown without being able to be written by one of them. It
// is empty when nothing was left out.
func FieldListNote(omitted int) string {
	if omitted <= 0 {
		return ""
	}
	return fmt.Sprintf("and %d more, not listed here", omitted)
}

// FieldListLine is FieldList's listing as one line: the bounded entries joined
// by ", ", and FieldListNote appended in brackets when anything was left out.
// It is for a listing that sits inside one sentence of this program's own (a
// refusal that names what it refused) rather than under a header of its own.
func FieldListLine(items []string) string {
	shown, omitted := FieldList(items)
	line := strings.Join(shown, ", ")
	if note := FieldListNote(omitted); note != "" {
		line += " (" + note + ")"
	}
	return line
}

// fieldErr is an error whose message is a field (Field) and whose cause is
// still the error it was made from.
type fieldErr struct{ err error }

func (e fieldErr) Error() string { return Field(e.err.Error()) }

func (e fieldErr) Unwrap() error { return e.err }

// FieldErr is err with Field applied to its message: the words an error
// carries are as often another program's as this one's — a provider's, an
// API's, terraform's own output — and a sentence a person reads must not take
// that error's lines, controls or length from it. The bound is on the text and
// never on the identity: errors.Is and errors.As still reach err through
// Unwrap, so a caller that reads an exit code off a typed error inside it (a
// *tf.ExitError, say) keeps reading it.
//
// A nil error stays nil, so a returning site can wrap unconditionally.
func FieldErr(err error) error {
	if err == nil {
		return nil
	}
	return fieldErr{err}
}
