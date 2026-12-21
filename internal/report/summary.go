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
	// OtherNote ends the Other line: what the screen left out, and where it is.
	OtherNote string
	Todo      []string
	Log       string
	// Rerun is the closing line of a failed run (G3), printed above the block.
	Rerun string
	ASCII bool
}

// ruleWidth is the length of the lines that fence the block off the step lines above it.
const ruleWidth = 60

// Render writes the block in the style's colour and the block's alphabet.
func (b SummaryBlock) Render(w io.Writer, s Style) {
	dot, rule := "·", strings.Repeat("─", ruleWidth)
	if b.ASCII {
		dot, rule = "-", strings.Repeat("-", ruleWidth)
	}
	fmt.Fprintln(w, s.Dim(rule))
	if b.Rerun != "" {
		fmt.Fprintln(w, b.Rerun)
	}
	fmt.Fprintln(w, s.Bold(b.Header))
	for _, g := range b.Groups {
		mark := s.painted(marks[g.Kind].g.text(b.ASCII), marks[g.Kind].c)
		fmt.Fprintf(w, "%s %s  %s\n", mark, g.Name, strings.Join(g.Steps, ", "))
	}
	if b.Other > 0 {
		noun := b.OtherNoun
		if noun == "" {
			noun = "steps"
		}
		if b.Other == 1 {
			noun = strings.TrimSuffix(noun, "s")
		}
		line := fmt.Sprintf("%s %d other %s, nothing to change", dot, b.Other, noun)
		if b.OtherNote != "" {
			line += "; " + b.OtherNote
		}
		fmt.Fprintln(w, s.Dim(line))
	} else if b.OtherNote != "" {
		fmt.Fprintln(w, s.Dim(dot+" "+b.OtherNote))
	}
	if len(b.Todo) > 0 {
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
