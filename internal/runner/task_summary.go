package runner

import (
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// taskSummaryHeading is the section of pr.md that holds the agent's summary
// of what was asked; maxTaskSummary bounds it in runes, since the
// description shows it on one line.
const (
	taskSummaryHeading = "Task"
	maxTaskSummary     = 400
)

// splitTaskSummary takes the agent's summary of the task out of body, the
// description it wrote: the first paragraph of the first `## Task` section,
// as one safe line. rest is body without that heading and paragraph and
// otherwise unchanged, because an agent may start its account right after
// the summary with no heading between them (F29). With no summary, or one
// that had to be cut, rest is body, so nothing the agent wrote is lost.
//
// body must be the agent's own text.
func splitTaskSummary(body string) (summary, rest string) {
	lines := strings.Split(body, "\n")
	inFence := false
	heading := slices.IndexFunc(lines, func(line string) bool {
		if handBackFence(line) {
			inFence = !inFence
		}
		return !inFence && isTaskHeading(line)
	})
	if heading < 0 {
		return "", body
	}
	start := heading + 1
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	end := start
	for end < len(lines) && !endsParagraph(lines[end]) {
		end++
	}
	paragraph := strings.Join(lines[start:end], "\n")
	summary = clippedInlineText(paragraph, math.MaxInt)
	if summary == "" {
		return "", body
	}
	if utf8.RuneCountInString(summary) > maxTaskSummary {
		return clippedInlineText(paragraph, maxTaskSummary), body
	}
	return summary, strings.Join(slices.Delete(lines, heading, end), "\n")
}

// isTaskHeading reports whether line is the `## Task` heading.
func isTaskHeading(line string) bool {
	name, level, ok := handBackHeading(line)
	return ok && level == 2 && strings.EqualFold(name, taskSummaryHeading)
}

// blockStart matches what opens a Markdown block handBackFence and
// handBackBullet do not know: a heading of any level, an ordered item, a
// quote, a table row, an HTML block, a tilde fence or a rule.
var blockStart = regexp.MustCompile(`^(#+(\s|$)|[0-9]+[.)](\s|$)|[><|]|~~~|(-{3,}|\*{3,}|_{3,})$)`)

// endsParagraph reports whether line is blank or opens a block of its own:
// an agent may write its account right under the summary with no blank line,
// and that must stay in the account.
func endsParagraph(line string) bool {
	line = strings.TrimSpace(line)
	_, _, bullet := handBackBullet(line)
	return line == "" || bullet || handBackFence(line) || blockStart.MatchString(line)
}
