package projectpolicy

import (
	"fmt"
	"strings"
)

// RepoProject is the Bitbucket project a repository is in; the zero value is
// "in no project", which no project pattern matches.
type RepoProject struct {
	Key  string
	UUID string
}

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
func MatchProjectPattern(pattern string, pins map[string]string, canonical string, project RepoProject) bool {
	ps, cs := strings.Split(pattern, "/"), strings.Split(canonical, "/")
	if len(ps) != 4 || len(cs) != 3 || ps[0] != "bitbucket" || cs[0] != "bitbucket" {
		return false
	}
	ws, key := ps[1], ps[2]
	if ws == "" || key == "" || strings.Contains(ws+key, "*") || ws != cs[1] || !matchSeg(ps[3], cs[2]) {
		return false
	}
	if uuid, pinned := pins[strings.ToLower(ws+"/"+key)]; pinned {
		return uuid != "" && strings.EqualFold(uuid, project.UUID)
	}
	return strings.EqualFold(key, project.Key)
}

// ValidWritePattern is ValidPattern for a command that writes a list: it also
// refuses a project pattern that could never match. Readers keep ValidPattern,
// since a tightened reader would halt every run of a node already published.
func ValidWritePattern(pattern string) error {
	if err := ValidPattern(pattern); err != nil {
		return err
	}
	segs := strings.Split(pattern, "/")
	if isProjectShape(segs) && strings.Contains(segs[0]+segs[1]+segs[2], "*") {
		return fmt.Errorf("pattern %q: a project is spelled bitbucket/<workspace>/<key>/<repo>, with no \"*\" before <repo>", pattern)
	}
	return nil
}
