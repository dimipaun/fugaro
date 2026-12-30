package projectpolicy

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
)

// RepoProject is config's: that package's secret lists take it, and this one
// imports it.
type RepoProject = config.RepoProject

// ProjectResolver answers which project a canonical Bitbucket repository is in.
// A repository it cannot see is the zero RepoProject and no error; an error is
// the lookup failing, and admits nothing.
type ProjectResolver interface {
	RepoProject(ctx context.Context, canonical string) (RepoProject, error)
}

// ProjectPattern splits "bitbucket/<ws>/<key>/<repo>". The workspace and key
// are literal; repo may carry "*". Only Bitbucket reads a third segment as a
// project, since it alone never nests repositories (D4741).
func ProjectPattern(p string) (ws, key, repo string, ok bool) {
	s := strings.Split(p, "/")
	if len(s) != 4 || s[0] != gitprov.KindBitbucket || s[1] == "" || s[2] == "" || s[3] == "" ||
		strings.Contains(s[1], "*") || strings.Contains(s[2], "*") {
		return "", "", "", false
	}
	return s[1], s[2], s[3], true
}

// AdmitsIn is Admits with project patterns decided by r.
func (p *Policy) AdmitsIn(ctx context.Context, r ProjectResolver, profile, canonical string) (bool, error) {
	if _, err := p.JobShapeFor(profile); err != nil {
		return false, err
	}
	return AdmitRepoIn(ctx, r, p.AllowRepos, p.BitbucketProjectPins, canonical)
}

// AdmissionRefusalIn is AdmissionRefusal with project patterns decided by r. A
// resolver's error is returned, never worded as a refusal.
func (p *Policy) AdmissionRefusalIn(ctx context.Context, r ProjectResolver, profile, canonical string) (string, error) {
	ok, err := p.AdmitsIn(ctx, r, profile, canonical)
	if err != nil || ok {
		return "", err
	}
	return NotAdmitted(p.AllowRepos, canonical), nil
}

// ProjectPins is bitbucket_project_pins: "<ws>/<key>" to a project UUID. RTDB
// refuses a "/" in a key, so the node holds them under escKey, as CloneURLs does.
type ProjectPins map[string]string

// MarshalJSON writes each pin under escKey.
func (ps ProjectPins) MarshalJSON() ([]byte, error) {
	out := make(map[string]string, len(ps))
	for k, uuid := range ps {
		out[escKey(k)] = uuid
	}
	return json.Marshal(out)
}

// UnmarshalJSON unescapes the keys and refuses a project named twice, in either
// spelling or case: which UUID won would depend on map order.
func (ps *ProjectPins) UnmarshalJSON(raw []byte) error {
	var entries map[string]string
	if err := json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	names, err := objectMemberNames(raw)
	if err != nil {
		return err
	}
	if err := checkNoDuplicateNames("bitbucket_project_pins", names); err != nil {
		return fmt.Errorf("projectpolicy: %w", err)
	}
	out := make(ProjectPins, len(entries))
	seen := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		name, err := unescKey(key)
		if err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
		if low := strings.ToLower(name); seen[low] {
			return fmt.Errorf("the project %q is pinned twice", low)
		} else {
			seen[low] = true
		}
		out[name] = entries[key]
	}
	*ps = out
	return nil
}
