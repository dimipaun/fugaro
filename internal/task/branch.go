package task

import (
	"regexp"
	"strings"
)

const maxSlugLen = 40

var slugWordRE = regexp.MustCompile(`[a-z0-9]+`)

// RunBranch is the branch a first run owns: fugaro/<run-id>--<slug of title>,
// or the bare fugaro/<run-id> when the title has no ASCII letter or digit.
func RunBranch(runID, title string) string {
	var slug string
	for _, w := range slugWordRE.FindAllString(strings.ToLower(title), -1) {
		if slug == "" {
			slug = w[:min(len(w), maxSlugLen)]
		} else if len(slug)+1+len(w) <= maxSlugLen {
			slug += "-" + w
		} else {
			break
		}
	}
	if slug == "" {
		return "fugaro/" + runID
	}
	return "fugaro/" + runID + "--" + slug
}
