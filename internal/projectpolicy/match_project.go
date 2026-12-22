package projectpolicy

import (
	"fmt"
	"strings"
)

// isProjectShape reports whether a split pattern names a project rather than a
// path: Bitbucket never nests, so its third of four segments is a project key.
// A wildcard provider counts, since it could stand for Bitbucket.
func isProjectShape(segs []string) bool {
	return len(segs) == 4 && (segs[0] == "bitbucket" || strings.Contains(segs[0], "*"))
}

// MatchProjectPattern reports whether "bitbucket/<ws>/<key>/<repo>" admits a
// canonical repository that Bitbucket says is in project. A pin ("<ws>/<key>"
// to UUID) is the only thing matched when there is one, so a reused key never
// widens admission. A wildcard provider, workspace or key matches nothing.
func MatchProjectPattern(pattern string, pins ProjectPins, canonical string, project RepoProject) bool {
	ws, key, repo, ok := ProjectPattern(pattern)
	cs := strings.Split(canonical, "/")
	if !ok || len(cs) != 3 || cs[0] != "bitbucket" || ws != cs[1] || !matchSeg(repo, cs[2]) {
		return false
	}
	// Any case, since a hand edit can write "acme/CORE" and a missed pin would
	// fall back to the key, which widens.
	pinned := false
	for name, uuid := range pins {
		if strings.EqualFold(name, ws+"/"+key) {
			if uuid == "" || !strings.EqualFold(uuid, project.UUID) {
				return false
			}
			pinned = true
		}
	}
	return pinned || strings.EqualFold(key, project.Key)
}

// ValidWritePattern is ValidPattern for a command that writes a list: it also
// refuses a project pattern that could never match. Readers keep ValidPattern,
// since a tightened reader would halt every run of a node already published.
func ValidWritePattern(pattern string) error {
	if err := ValidPattern(pattern); err != nil {
		return err
	}
	if _, _, _, ok := ProjectPattern(pattern); !ok && isProjectShape(strings.Split(pattern, "/")) {
		return fmt.Errorf("pattern %q: a project is spelled bitbucket/<workspace>/<key>/<repo>, with no \"*\" before <repo>", pattern)
	}
	return nil
}
