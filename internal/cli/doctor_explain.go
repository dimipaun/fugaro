package cli

import (
	"fmt"
	"io"
	"strings"
)

const doctorExplainWidth = 78

// printDoctorExplain prints the whole Problem and Fix of the finding id names:
// the check with that ID, or every instance of a series by its key. The screen
// only ever shows the short forms, so this is where the full text is read.
func printDoctorExplain(out io.Writer, checks []doctorCheck, id string) error {
	var hit []doctorCheck
	var ids []string
	for _, c := range checks {
		if c.Problem != "" && (c.ID == id || doctorSeriesKey(c.ID) == id) {
			hit = append(hit, c)
			ids = append(ids, c.ID)
		}
	}
	if len(hit) == 0 {
		return fmt.Errorf("no finding %q: `fugaro doctor --all` lists them", id)
	}
	fmt.Fprintf(out, "matched: %s\n", strings.Join(ids, ", "))
	for _, c := range hit {
		fmt.Fprintf(out, "\n%s\n", c.ID)
		fmt.Fprintln(out, doctorWrap("problem: "+c.Problem, doctorExplainWidth))
		if c.Fix != "" {
			fmt.Fprintln(out, doctorWrap("fix: "+c.Fix, doctorExplainWidth))
		}
	}
	return nil
}

// doctorWrap breaks s at spaces so no line passes width, unless one word does.
func doctorWrap(s string, width int) string {
	var b strings.Builder
	n := 0
	for i, w := range strings.Fields(s) {
		l := len([]rune(w))
		switch {
		case i == 0:
		case n+1+l > width:
			b.WriteString("\n  ")
			n = 2
		default:
			b.WriteByte(' ')
			n++
		}
		b.WriteString(w)
		n += l
	}
	return b.String()
}
