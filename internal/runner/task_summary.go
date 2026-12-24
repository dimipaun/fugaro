package runner

import (
	"slices"
	"strings"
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
// the summary with no heading between them (F29). With no summary, rest is
// body.
//
// body must be the agent's own text: rawPRText's fallback puts the whole
// brief under the same heading.
func splitTaskSummary(body string) (summary, rest string) {
	lines := strings.Split(body, "\n")
	inFence := false
	heading := slices.IndexFunc(lines, func(line string) bool {
		if handBackFence(line) {
			inFence = !inFence
		}
		name, level, ok := handBackHeading(line)
		return !inFence && ok && level == 2 && strings.EqualFold(name, taskSummaryHeading)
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
	summary = clippedInlineText(strings.Join(lines[start:end], "\n"), maxTaskSummary)
	if summary == "" {
		return "", body
	}
	return summary, strings.Join(slices.Delete(lines, heading, end), "\n")
}

// endsParagraph reports whether line is not prose: blank, a fence, or a
// heading of any level. handBackHeading knows only the first two levels, and
// a `### ` heading must not be read as the summary.
func endsParagraph(line string) bool {
	text := strings.TrimSpace(line)
	hashes := len(text) - len(strings.TrimLeft(text, "#"))
	return text == "" || handBackFence(line) || hashes > 0 && (hashes == len(text) || text[hashes] == ' ')
}
