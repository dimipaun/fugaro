package safetext

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// exitErr is a stand-in for a typed error a caller decides on (tf.ExitError is
// the real one): FieldErr must not cost it.
type exitErr struct{ code int }

func (e *exitErr) Error() string { return "exit status 1" }

// TestFieldErrBoundsTheMessageAndKeepsTheCause: an error's own words are
// bounded like any other untrusted value, and errors.Is/errors.As still reach
// through the bound — a wrapper that dropped them would change which exit code
// a caller reads.
func TestFieldErrBoundsTheMessageAndKeepsTheCause(t *testing.T) {
	if FieldErr(nil) != nil {
		t.Error("FieldErr(nil) is not nil")
	}
	cause := &exitErr{code: 1}
	err := FieldErr(fmt.Errorf("reading the marker of p: %w", cause))
	if !errors.Is(err, cause) {
		t.Error("errors.Is does not reach the cause through FieldErr")
	}
	var typed *exitErr
	if !errors.As(err, &typed) || typed.code != 1 {
		t.Errorf("errors.As through FieldErr = %v, %v", typed, err)
	}
	if !strings.Contains(err.Error(), "reading the marker of p") {
		t.Errorf("FieldErr dropped the wrapping sentence: %q", err.Error())
	}
	// A second wrap keeps the bound and the chain.
	twice := fmt.Errorf("terraform: %w", err)
	if !errors.Is(twice, cause) {
		t.Error("a wrap of a FieldErr does not reach the cause")
	}
	if !strings.HasSuffix(twice.Error(), "exit status 1") {
		t.Errorf("twice = %q", twice.Error())
	}

	// A multi-line, escape-laden, enormous message comes out as one bounded
	// field, with none of it left to reach a terminal.
	hostile := errors.New("a\nforged line\x1b[2J‮reversed " + strings.Repeat("x", 10000))
	got := FieldErr(hostile).Error()
	for _, bad := range []string{"\n", "\x1b", "‮"} {
		if strings.Contains(got, bad) {
			t.Errorf("FieldErr left %q in %q", bad, got)
		}
	}
	if n := len([]rune(got)); n != FieldMax || !strings.HasSuffix(got, "…") {
		t.Errorf("FieldErr of a 10k message is %d runes (want %d, ending in an ellipsis)", n, FieldMax)
	}
}

func TestStripDropsWhatOneLineMarks(t *testing.T) {
	in := "a\x1b]52;c;AAAA\x07b\r\nc​d‮e\x00\xff\tf g"
	if got := Strip(in); got != "abcdefg" {
		t.Fatalf("Strip = %q", got)
	}
	if got := OneLine("x\x1b[2Jy‮z"); got != "xy?z" {
		t.Fatalf("OneLine = %q", got)
	}
}

func TestClip(t *testing.T) {
	if Clip("héllo", 3) != "hél" || Clip("ab", 5) != "ab" || Clip("ab", 0) != "" || Clip(strings.Repeat("é", 9), 4) != "éééé" {
		t.Fatal("Clip")
	}
}

// TestOneLineEscapesLineAndParagraphSeparators: U+2028 and U+2029 are not
// C0/C1 controls, so they need their own spoofing() entry; some terminals
// treat them as a line break, which would let a field forge a line of its
// own the same way a raw '\n' would.
func TestOneLineEscapesLineAndParagraphSeparators(t *testing.T) {
	lineSep := "a" + string(rune(0x2028)) + "b"
	paraSep := "a" + string(rune(0x2029)) + "b"
	if got := OneLine(lineSep); got != "a?b" {
		t.Errorf("OneLine(line separator) = %q, want a?b", got)
	}
	if got := OneLine(paraSep); got != "a?b" {
		t.Errorf("OneLine(paragraph separator) = %q, want a?b", got)
	}
}

// TestTableCellEscapesTab: TableCell is OneLine for a tabwriter cell, where
// a literal tab would open a new column instead of staying put; OneLine
// itself keeps it (it's meant for standalone lines, not a shared row).
func TestTableCellEscapesTab(t *testing.T) {
	in := "a\tb"
	if got := OneLine(in); got != in {
		t.Fatalf("OneLine(%q) = %q, want it unchanged (tab is ordinary on its own line)", in, got)
	}
	if got := TableCell(in); got != "a?b" {
		t.Fatalf("TableCell(%q) = %q, want a?b", in, got)
	}
	// Otherwise identical to OneLine: newline, ESC and bidi still escaped.
	hostile := "a\nb" + string(rune(0x1b)) + "[2Jc" + string(rune(0x202e)) + "d"
	if TableCell(hostile) != OneLine(hostile) {
		t.Errorf("TableCell and OneLine disagree on %q: %q vs %q", hostile, TableCell(hostile), OneLine(hostile))
	}
}

// TestJSONTextKeepsTheDocumentWhole: the difference from MultiLine is what an
// introducer takes with it. A run's own value can carry a C1 control, which a
// JSON encoder writes as itself, so the bytes after it in the document are the
// document's — the quote ending the string it sat in, the comma after it, the
// brace after that. MultiLine reads them as the rest of a sequence and drops
// them; JSONText leaves them and the document parseable.
func TestJSONTextKeepsTheDocumentWhole(t *testing.T) {
	const doc = `{"field":"a value a run wrote: %s","after":"another field"}`
	// The case the function exists for, stated once: the terminal rule over the
	// same document answers text no client can parse. If this ever stops being
	// true, JSONText has no reason left to exist.
	if csi := fmt.Sprintf(doc, string(rune(0x9b))); json.Valid([]byte(MultiLine(csi))) {
		t.Errorf("MultiLine(%q) is JSON: the C1 introducer no longer costs the document its own bytes", csi)
	}
	for _, spoof := range []string{
		string(rune(0x9b)), string(rune(0x9b)) + "31m", string(rune(0x9d)), string(rune(0x202e)), string(rune(0x1b)) + "[31m",
	} {
		in := fmt.Sprintf(doc, spoof)
		got := JSONText(in)
		if !json.Valid([]byte(got)) {
			t.Fatalf("JSONText(%q) = %q, which is not JSON", in, got)
		}
		var parsed struct {
			Field string `json:"field"`
			After string `json:"after"`
		}
		if err := json.Unmarshal([]byte(got), &parsed); err != nil {
			t.Fatalf("JSONText(%q) = %q, which does not decode: %v", in, got, err)
		}
		if parsed.After != "another field" || !strings.Contains(parsed.Field, "a value a run wrote") {
			t.Errorf("JSONText(%q) = %q; want the document's own fields, with the character redacted and the text kept", in, got)
		}
		if strings.ContainsAny(got, string(rune(0x9b))+string(rune(0x9d))+string(rune(0x1b))+string(rune(0x202e))) {
			t.Errorf("JSONText(%q) = %q; want the character a reader obeys redacted", in, got)
		}
	}
	// A document with nothing to redact is returned as it was, and so is one
	// whose only control is the escape a JSON encoder writes.
	plain := fmt.Sprintf(doc, "an ordinary value")
	if JSONText(plain) != plain {
		t.Errorf("JSONText(%q) = %q, want it unchanged", plain, JSONText(plain))
	}
	escaped := fmt.Sprintf(doc, `\u009b is how an encoder would write it`)
	if JSONText(escaped) != escaped {
		t.Errorf("JSONText(%q) = %q, want the encoder's own escape left alone", escaped, JSONText(escaped))
	}
}

// Field is the one bound every refusal puts an untrusted value through: one
// line, no C0, C1, bidi or format character, and a cap with an ellipsis.
func TestFieldIsOneBoundedPlainLine(t *testing.T) {
	csi, rlo := string(rune(0x9b)), string(rune(0x202e))
	for in, want := range map[string]string{
		"google_storage_bucket.a":          "google_storage_bucket.a",
		"a" + csi + "31mb":                 "ab",
		"a" + rlo + "b":                    "ab",
		"a\nforged line":                   "a forged line",
		"a\r\n\t  b":                       "a b",
		"a\x1b[2Jb\x00c":                   "abc",
		"a" + string(rune(0x2028)) + "b":   "a b",
		"a" + string(rune(0x85)) + "b":     "a b",
		"a" + string(rune(0x2066)) + "b​c": "abc",
		"a\xffb":                           "ab",
		"a" + string(rune(0xfff9)) + "b" + string(rune(0x0600)) + "c": "abc",
	} {
		if got := Field(in); got != want {
			t.Errorf("Field(%q) = %q, want %q", in, got, want)
		}
	}
	long := Field(strings.Repeat("x", 10000))
	if n := len([]rune(long)); n != FieldMax || !strings.HasSuffix(long, "…") {
		t.Errorf("a 10k value is %d runes (want %d, ending in an ellipsis)", n, FieldMax)
	}
	if exact := strings.Repeat("y", FieldMax); Field(exact) != exact {
		t.Error("a value at the cap was cut")
	}
}

// FieldList is the listing every printed list of untrusted values goes
// through: each entry a Field, at most FieldListMax of them, and an honest
// count of the rest.
func TestFieldListBoundsEveryEntryAndTheCount(t *testing.T) {
	hostile := []string{"ok.a", "csi" + string(rune(0x9b)) + "31m.b", "bidi" + string(rune(0x202e)) + ".c",
		"forged\nd.e", strings.Repeat("z", 10000)}

	t.Run("under the cap", func(t *testing.T) {
		shown, omitted := FieldList(hostile)
		if len(shown) != len(hostile) || omitted != 0 {
			t.Fatalf("FieldList showed %d and left out %d, want %d and 0", len(shown), omitted, len(hostile))
		}
		if shown[0] != "ok.a" {
			t.Errorf("an ordinary entry reads as %q, want it unchanged", shown[0])
		}
		for i, s := range shown {
			if s != Field(hostile[i]) {
				t.Errorf("entry %d = %q, want Field of it (%q)", i, s, Field(hostile[i]))
			}
		}
		if n := len([]rune(shown[4])); n != FieldMax {
			t.Errorf("the 10k entry is %d runes, want %d", n, FieldMax)
		}
		if FieldListNote(omitted) != "" {
			t.Errorf("a listing that left nothing out carries a note: %q", FieldListNote(omitted))
		}
	})

	t.Run("over the cap", func(t *testing.T) {
		many := make([]string, FieldListMax+5)
		for i := range many {
			many[i] = fmt.Sprintf("google_storage_bucket.a%d", i)
		}
		shown, omitted := FieldList(many)
		if len(shown) != FieldListMax || omitted != 5 {
			t.Fatalf("FieldList showed %d and left out %d, want %d and 5", len(shown), omitted, FieldListMax)
		}
		if shown[FieldListMax-1] != many[FieldListMax-1] {
			t.Errorf("the last shown entry is %q, want %q", shown[FieldListMax-1], many[FieldListMax-1])
		}
		if note := FieldListNote(omitted); note != "and 5 more, not listed here" {
			t.Errorf("FieldListNote(5) = %q", note)
		}
		line := FieldListLine(many)
		note := " (" + "and 5 more, not listed here" + ")"
		if !strings.HasSuffix(line, note) {
			t.Errorf("FieldListLine does not flag the truncation: %q", line)
		}
		// The listing itself, without the note's own comma: one separator per
		// shown entry but the last, so no entry past the cap reached the line.
		if n := strings.Count(strings.TrimSuffix(line, note), ","); n != FieldListMax-1 {
			t.Errorf("the line carries %d separators, want %d (one per shown entry)", n, FieldListMax-1)
		}
	})

	t.Run("the boundary", func(t *testing.T) {
		exact := make([]string, FieldListMax)
		for i := range exact {
			exact[i] = "a"
		}
		shown, omitted := FieldList(exact)
		if len(shown) != FieldListMax || omitted != 0 {
			t.Errorf("a list of exactly FieldListMax is shown as %d with %d left out", len(shown), omitted)
		}
	})

	t.Run("empty", func(t *testing.T) {
		shown, omitted := FieldList(nil)
		if len(shown) != 0 || omitted != 0 || FieldListLine(nil) != "" {
			t.Errorf("an empty list is shown as %q with %d left out", shown, omitted)
		}
	})
}

// TestFieldKeepsALegitimateAddressAndIsIdempotent: the bound is for display,
// and a display that reads differently from the address it shows is a listing
// of something the owner never wrote. A plan's addresses carry brackets,
// quotes, slashes, colons, dashes, at-signs and non-ASCII letters, and every
// one of them reads back exactly; and bounding a bounded value changes
// nothing, so a value bounded at two layers (an error FieldErr'd and then
// quoted by its caller) reads the same as one bounded once.
func TestFieldKeepsALegitimateAddressAndIsIdempotent(t *testing.T) {
	for _, a := range []string{
		`google_storage_bucket.data`,
		`module.net["eu-west1"].google_compute_network.vpc[0]`,
		`google_project_iam_member.m["roles/viewer:user:a@example.com"]`,
		`module.a.module.b.google_cloud_run_v2_job.web["café_ü-1"]`,
		`data.google_project.p`,
	} {
		if got := Field(a); got != a {
			t.Errorf("Field(%q) = %q, want the address unchanged", a, got)
		}
	}
	for _, in := range []string{
		"plain", "a\nb\tc", "a" + string(rune(0x202e)) + "b", strings.Repeat("x", 10000),
		strings.Repeat("y", FieldMax+1), "  lead and trail  ", "a\x1b]8;;http://x\x07b",
	} {
		once := Field(in)
		if twice := Field(once); twice != once {
			t.Errorf("Field is not idempotent on %.40q: once %.60q, twice %.60q", in, once, twice)
		}
	}
}

func TestScreenCutsAWholeLineAtTheLaconicBound(t *testing.T) {
	long := "warn: " + strings.Repeat("x", 600) + "\n\x1b[31m"
	got := Screen(long)
	if n := len([]rune(got)); n != ScreenMax || !strings.HasSuffix(got, "…") || strings.ContainsAny(got, "\n\x1b") {
		t.Errorf("Screen = %d runes %q", n, got)
	}
	if got := Screen("a short line"); got != "a short line" {
		t.Errorf("Screen changed a short line: %q", got)
	}
}

// FieldUncut is Field's rewrites without Field's length bound, for a value
// that has to be read EXACTLY as it is: a value the caller encoded so that
// nothing Field does can change it (an identity printed for its owner to paste
// back) is printed whole, and a cut one would be text that matches nothing.
func TestFieldUncutIsFieldWithoutTheCut(t *testing.T) {
	csi, rlo := string(rune(0x9b)), string(rune(0x202e))
	for in, want := range map[string]string{
		"google_storage_bucket.a":        "google_storage_bucket.a",
		"a" + csi + "31mb":               "ab",
		"a" + rlo + "b":                  "ab",
		"a\nforged line":                 "a forged line",
		"a\r\n\t  b":                     "a b",
		"a\x1b[2Jb\x00c":                 "abc",
		"a" + string(rune(0x2028)) + "b": "a b",
		"":                               "",
		"   ":                            "",
	} {
		if got := FieldUncut(in); got != want {
			t.Errorf("FieldUncut(%q) = %q, want %q", in, got, want)
		}
	}
	// The one difference: no cut, so a value over FieldMax is whole, and it
	// carries no ellipsis (a marker that would be four bytes the value does
	// not have).
	long := strings.Repeat("x", 10000)
	if got := FieldUncut(long); got != long {
		t.Errorf("a 10k value came back %d runes, want it whole", len([]rune(got)))
	}
	if got := FieldUncut(strings.Repeat("y", FieldMax+1)); strings.HasSuffix(got, "…") {
		t.Error("a value over the cap came back with Field's cut marker")
	}
	// And below the cap it is Field, so a caller choosing between them changes
	// nothing but the bound.
	for _, in := range []string{"plain", "a\nb\tc", "a" + rlo + "b", "  lead and trail  "} {
		if got, want := FieldUncut(in), Field(in); got != want {
			t.Errorf("FieldUncut(%q) = %q, Field = %q, want them equal below the cap", in, got, want)
		}
	}
}

func TestMultiLineKeepsOnlyWhatJoinsEmoji(t *testing.T) {
	const zwj, vs = "\u200d", "\ufe0f"
	for in, want := range map[string]string{
		"👩🏽" + zwj + "💻":           "👩🏽" + zwj + "💻",
		"❤" + vs + zwj + "🔥":       "❤" + vs + zwj + "🔥",
		"🤷" + zwj + "♀" + vs + ".": "🤷" + zwj + "♀" + vs + ".",
		"a" + zwj + "b" + vs:       "a?b?",
		"👩" + zwj + "b":            "👩?b",
		"👩" + zwj + zwj + "💻":      "👩??💻",
		"👩" + vs + vs + zwj:        "👩" + vs + "??",
		zwj + "💻":                  "?💻",
		"👩\u200b💻\ufe01":           "👩?💻?",
		"⏱" + vs + "ℹ" + vs + "▶" + vs + "↩" + vs + "⤴" + vs + "©" + vs: "⏱" + vs + "ℹ" + vs + "▶" + vs + "↩" + vs + "⤴" + vs + "©" + vs,
		"1" + vs + "\u20e3#" + vs + "\u20e3":                            "1" + vs + "\u20e3#" + vs + "\u20e3",
		"1" + vs + "2+" + vs + "a" + vs + "\u20e3":                      "1?2+?a?\u20e3",
		"1" + vs + vs + "\u20e3▶" + vs + vs + "▶" + zwj + "▶":           "1??\u20e3▶" + vs + "?▶?▶",
	} {
		if got := MultiLine(in); got != want {
			t.Errorf("MultiLine(%+q) = %+q, want %+q", in, got, want)
		}
	}
	if got := OneLine("👩" + zwj + "💻"); got != "👩?💻" {
		t.Errorf("OneLine = %+q", got)
	}
}
