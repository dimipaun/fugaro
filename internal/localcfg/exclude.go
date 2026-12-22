package localcfg

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

var (
	projectKeyRE  = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	bitbucketUUID = regexp.MustCompile(`^\{[0-9a-fA-F-]{36}\}$`)
)

// ProjectForm splits a project exclusion into its workspace and key:
// `bitbucket/<ws>/<KEY>/<repo>`, or the older `bitbucket/<ws>/@<KEY>/*`. A
// leading "@" is not a repository character, so it never reads as a name.
func ProjectForm(entry string) (ws, key string, ok bool) {
	segs := strings.Split(entry, "/")
	if len(segs) == 4 && segs[0] == "bitbucket" && strings.HasPrefix(segs[2], "@") {
		return segs[1], segs[2][1:], segs[3] == "*"
	}
	ws, key, _, ok = projectpolicy.ProjectPattern(entry)
	return ws, key, ok
}

func (c *Config) validateExcludeRepos(bad func(string, ...any)) {
	for i, e := range c.ExcludeRepos {
		at := fmt.Sprintf("exclude_repos[%d]", i)
		segs := strings.Split(e, "/")
		switch {
		case len(segs) < 3 || !slices.Contains(config.Providers, segs[0]):
			bad("%s: %q must start with a git provider and name an owner and a repository, as in bitbucket/archive/*", at, e)
		case strings.Contains(e, "/@"):
			ws, key, ok := ProjectForm(e)
			switch {
			case segs[0] != "bitbucket":
				bad("%s: %q: the @KEY project form is Bitbucket only", at, e)
			case !ok || ws == "" || strings.Contains(ws, "*") || !projectKeyRE.MatchString(key):
				bad("%s: %q must be bitbucket/<workspace>/@<KEY>/*, with a literal workspace and project key", at, e)
			// The workspace is compared exactly with the lowercase listing, so
			// another spelling would exclude nothing: refused, never ignored.
			case projectpolicy.ValidPattern("bitbucket/"+ws+"/*") != nil:
				bad("%s: %q: write the workspace as listed, in lower case: %s", at, e, strings.ToLower(ws))
			}
		default:
			if err := projectpolicy.ValidPattern(e); err != nil {
				bad("%s: %v", at, err)
			}
		}
	}
}

// pruneExcludeUUIDs drops the rows of exclude_project_uuids that name no
// project-form entry or hold no UUID: fugaro writes the map, so a bad row is
// never worth refusing the file for, and the next write leaves it out.
func (c *Config) pruneExcludeUUIDs() {
	for k, v := range c.ExcludeProjectUUIDs {
		if _, _, ok := ProjectForm(k); !ok || !slices.Contains(c.ExcludeRepos, k) || !bitbucketUUID.MatchString(v) {
			delete(c.ExcludeProjectUUIDs, k)
		}
	}
	if len(c.ExcludeProjectUUIDs) == 0 {
		c.ExcludeProjectUUIDs = nil
	}
}

// Excluded names the first exclude_repos entry that keeps a listed repository
// out of a bulk enrolment. A project form matches the recorded UUID alone, so a
// key a later project reuses is not excluded, and the key only until one is
// recorded.
func (c *Config) Excluded(canonical, projectKey, projectUUID string) (string, bool) {
	for _, e := range c.ExcludeRepos {
		ws, key, isProject := ProjectForm(e)
		if !isProject {
			if projectpolicy.MatchRepo(e, canonical) {
				return e, true
			}
			continue
		}
		var pins projectpolicy.ProjectPins
		if u := c.ExcludeProjectUUIDs[e]; u != "" {
			pins = projectpolicy.ProjectPins{ws + "/" + key: u}
		}
		repo := e[strings.LastIndex(e, "/")+1:]
		if projectpolicy.MatchProjectPattern("bitbucket/"+ws+"/"+key+"/"+repo, pins, canonical, projectpolicy.RepoProject{Key: projectKey, UUID: projectUUID}) {
			return e, true
		}
	}
	return "", false
}

// UnresolvedExclusions names each project-form entry, with no recorded UUID,
// whose workspace is a key of listed (workspace to the project keys it holds)
// and whose key none of them matches. Entries for other workspaces are not
// judged.
func (c *Config) UnresolvedExclusions(listed map[string][]string) []string {
	var out []string
	for _, e := range c.ExcludeRepos {
		ws, key, ok := ProjectForm(e)
		keys, isListed := listed[ws]
		if !ok || !isListed || c.ExcludeProjectUUIDs[e] != "" {
			continue
		}
		found := false
		for _, k := range keys {
			found = found || strings.EqualFold(k, key)
		}
		if !found {
			out = append(out, e)
		}
	}
	return out
}
