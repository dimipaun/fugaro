package cli

import (
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/dimipaun/fugaro/internal/report"
)

const doctorExplainWidth = 78

// printDoctorExplain prints the whole Problem and Fix of the finding id names:
// the check with that ID, or every instance of a series by its key. The screen
// only ever shows the short forms, so this is where the full text is read.
func printDoctorExplain(out io.Writer, checks []doctorCheck, id string) error {
	s := doctorStyle(out)
	found := false
	for _, c := range checks {
		if c.Problem == "" || (c.ID != id && doctorSeriesKey(c.ID) != id) {
			continue
		}
		found = true
		fmt.Fprintf(out, "\n%s\n", s.Header(c.ID)+doctorTag(s, c.ID))
		fmt.Fprintln(out, doctorExplainProblem(s, c))
		if c.Fix != "" {
			fmt.Fprintln(out, s.Bold("Fix:")+doctorExplainFix(s, c.Fix))
		}
	}
	if !found {
		return fmt.Errorf("no finding %q: `fugaro doctor --all` lists them", id)
	}
	return nil
}

// doctorExplainProblem is the problem under its severity's label; an info line
// is neither an error nor a warning, so it has none, and nor has a passing check.
func doctorExplainProblem(s report.Style, c doctorCheck) string {
	switch {
	case c.OK:
	case doctorSeverityRank(c) == 0:
		return s.Error(doctorWrap(s, c.Problem, len("Error: ")))
	case c.Severity == "warning":
		return s.Warning(doctorWrap(s, c.Problem, len("Warning: ")))
	}
	return doctorWrap(s, c.Problem, 0)
}

// doctorExplainFix leaves a gcloud command that is the fix, or ends it,
// unbroken on a line of its own, so it can be pasted; the prose wraps.
func doctorExplainFix(s report.Style, fix string) string {
	cmd := doctorTailCommand(fix)
	if strings.HasPrefix(fix, "gcloud ") {
		cmd = fix
	}
	if !strings.HasPrefix(cmd, "gcloud ") || doctorProse.MatchString(doctorUnquoted(cmd)) {
		return " " + doctorWrap(s, fix, len("Fix: "))
	}
	lead := strings.TrimSpace(fix[:strings.Index(fix, cmd)])
	if lead != "" {
		lead = " " + doctorWrap(s, lead, len("Fix: "))
	}
	return lead + "\n  " + s.Command(cmd)
}

// doctorProse is what marks a fix as going on past its command.
var doctorProse = regexp.MustCompile("[;,.:] | \\(|`")

// doctorExplainWord is one unit of a wrapped line: a word, or a whole
// backticked span with the punctuation that touches it.
var doctorExplainWord = regexp.MustCompile("[^\\s`]*`[^`]*`[^\\s`]*|\\S+")

// doctorWrap breaks text at spaces so no line passes doctorExplainWidth, unless
// one word does. A backticked command is one word, drawn as a command; used is
// the columns the label before the text takes.
func doctorWrap(s report.Style, text string, used int) string {
	var b strings.Builder
	n := used
	for i, w := range doctorExplainWord.FindAllString(text, -1) {
		l := len([]rune(w))
		switch {
		case i == 0:
		case n+1+l > doctorExplainWidth:
			b.WriteString("\n  ")
			n = 2
		default:
			b.WriteByte(' ')
			n++
		}
		b.WriteString(doctorFixSpan.ReplaceAllStringFunc(w, s.Command))
		n += l
	}
	return b.String()
}
