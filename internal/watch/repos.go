package watch

import (
	"fmt"
	"strings"
)

// ShortRepos is a run's repositories as one cell: the repository it writes
// first, then its read-only context repositories, each shortened to the name
// without its owner, and " +N" when more than max are left out. A name keeps
// its owner only where another name of the same run shares its last segment,
// so two repositories never read as one.
//
// It is the rule the console's shortRepos answers too
// (console/src/shared/repos.ts); the two are held value for value, case by
// case (docs/console-fixes-dec/contract-repos.md, D3705).
//
// max is how many names are written before the count; max <= 0 writes them
// all. The collision rule reads every name of the run, not only the ones
// written, so a name is spelled the same way at any cut. A run with no
// repositories is "".
func ShortRepos(repo string, context []string, max int) string {
	names := orderedRepos(repo, context)
	if len(names) == 0 {
		return ""
	}
	segments := make(map[string]int, len(names))
	for _, name := range names {
		segments[segment(name)]++
	}
	shown := len(names)
	if max > 0 && max < shown {
		shown = max
	}
	parts := make([]string, 0, shown)
	for _, name := range names[:shown] {
		if segments[segment(name)] > 1 {
			parts = append(parts, name)
			continue
		}
		parts = append(parts, segment(name))
	}
	out := strings.Join(parts, ", ")
	if shown < len(names) {
		out += fmt.Sprintf(" +%d", len(names)-shown)
	}
	return out
}

// orderedRepos is repo then context, without duplicates and without empty
// names.
func orderedRepos(repo string, context []string) []string {
	out := make([]string, 0, 1+len(context))
	seen := make(map[string]bool, 1+len(context))
	for _, name := range append([]string{repo}, context...) {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// segment is a repository name's owner-less half: the text after the last
// slash, or the whole name when it has none.
func segment(repo string) string {
	if i := strings.LastIndexByte(repo, '/'); i >= 0 {
		return repo[i+1:]
	}
	return repo
}
