package report

import (
	"fmt"
	"io"
	"strings"
)

// SummaryGroup is one group that did something: its steps' summaries are
// joined on the group's line. Groups are plain strings because initflow, which
// names them, imports this package.
type SummaryGroup struct {
	Kind  Kind
	Name  string
	Steps []string
}

// SummaryBlock is the end of an update's screen (D4447): the header, a line per
// group that did something, the count of the rest, what is left to do and the
// log's path.
type SummaryBlock struct {
	Header string
	Groups []SummaryGroup
	// Other is the number of steps that had nothing to change.
	Other int
	// OtherNoun names what Other counts; empty keeps "steps", update's word.
	OtherNoun string
	// OtherVerb follows the count; empty keeps "unchanged", update's word.
	OtherVerb string
	// OtherNote ends the Other line: what the screen left out, and where it is.
	OtherNote string
	// Note is one more line under the count, about no step.
	Note string
	Todo []string
	Log  string
	// Rerun is the closing line of a failed run (G3), printed above the block.
	Rerun string
	ASCII bool
}

// ruleWidth is the length of the lines that fence the block off the step lines above it.
const ruleWidth = 60

// Render writes the block in the style's colour and the block's alphabet.
func (b SummaryBlock) Render(w io.Writer, s Style) {
	bar := "─"
	if b.ASCII {
		bar = "-"
	}
	rule := strings.Repeat(bar, ruleWidth)
	const label = " SUMMARY "
	left := (ruleWidth - len(label)) / 2
	fmt.Fprintln(w, s.Dim(strings.Repeat(bar, left)+label+strings.Repeat(bar, ruleWidth-len(label)-left)))
	if b.Rerun != "" {
		fmt.Fprintln(w, b.Rerun)
	}
	if b.Header != "" {
		fmt.Fprintln(w, s.Bold(b.Header))
	}
	// A table with no mark on a done group, so it never reads as one more step line.
	width := 0
	for _, g := range b.Groups {
		width = max(width, len(g.Name))
	}
	for _, g := range b.Groups {
		mark := " "
		if g.Kind != KindDone {
			mark = s.painted(marks[g.Kind].g.text(b.ASCII), marks[g.Kind].c)
		}
		fmt.Fprintf(w, "%s %s%s  %s\n", mark, s.Bold(g.Name), strings.Repeat(" ", width-len(g.Name)), strings.Join(g.Steps, ", "))
	}
	if b.Other > 0 {
		noun := b.OtherNoun
		if noun == "" {
			noun = "steps"
		}
		if b.Other == 1 {
			noun = strings.TrimSuffix(noun, "s")
		}
		verb := b.OtherVerb
		if verb == "" {
			verb = "unchanged"
		}
		line := fmt.Sprintf("%d %s %s", b.Other, noun, verb)
		if b.OtherNote != "" {
			line += "; " + b.OtherNote
		}
		fmt.Fprintln(w, "  "+s.Dim(line))
	} else if b.OtherNote != "" {
		fmt.Fprintln(w, "  "+s.Dim(b.OtherNote))
	}
	if b.Note != "" {
		fmt.Fprintln(w, "  "+b.Note)
	}
	if len(b.Todo) > 0 && (len(b.Groups) > 0 || b.Other > 0 || b.OtherNote != "") {
		fmt.Fprintln(w)
	}
	switch len(b.Todo) {
	case 0:
	case 1:
		fmt.Fprintln(w, s.Bold("Next:")+" "+b.Todo[0])
	default:
		fmt.Fprintln(w, s.Bold("To do"))
		for i, t := range b.Todo {
			fmt.Fprintf(w, "  %d. %s\n", i+1, t)
		}
	}
	if b.Log != "" {
		fmt.Fprintln(w, s.Dim("Log: "+b.Log))
	}
	fmt.Fprintln(w, s.Dim(rule))
}
