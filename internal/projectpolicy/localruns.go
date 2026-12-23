package projectpolicy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/dimipaun/fugaro/internal/task"
)

// LocalRunsMode is what a local run may hold on the person's machine (D4539).
type LocalRunsMode string

const (
	// LocalRunsOff runs nothing locally. Absent means this.
	LocalRunsOff LocalRunsMode = "off"
	// LocalRunsNoSecrets runs locally any workflow that declares no secrets.
	LocalRunsNoSecrets LocalRunsMode = "no-secrets"
	// LocalRunsAll runs any workflow locally, its admitted secrets included.
	LocalRunsAll LocalRunsMode = "all"
)

// localRunsRank orders the modes from the tightest. Absent ranks as off.
var localRunsRank = map[LocalRunsMode]int{LocalRunsOff: 0, LocalRunsNoSecrets: 1, LocalRunsAll: 2}

// Looser reports whether m lets a local run hold more than o; absent is off.
func (m LocalRunsMode) Looser(o LocalRunsMode) bool { return localRunsRank[m] > localRunsRank[o] }

// LocalRuns is the node's local_runs block.
type LocalRuns struct {
	Mode LocalRunsMode `json:"mode,omitempty"`
	// Repos tightens Mode for one repository, by canonical name.
	Repos LocalRunsRepos `json:"repos,omitempty"`
}

// LocalRunsRepos is keyed by canonical repository name, escaped on the node as
// RepoImages is (RTDB refuses "/" in a key).
type LocalRunsRepos map[string]LocalRunsMode

// MarshalJSON escapes the keys.
func (m LocalRunsRepos) MarshalJSON() ([]byte, error) {
	out := make(map[string]LocalRunsMode, len(m))
	for canonical, mode := range m {
		out[escKey(canonical)] = mode
	}
	return json.Marshal(out)
}

// UnmarshalJSON unescapes the keys, refusing two spellings of one repository.
func (m *LocalRunsRepos) UnmarshalJSON(raw []byte) error {
	names, err := objectMemberNames(raw)
	if err != nil {
		return err
	}
	if err := checkNoDuplicateNames("local_runs.repos", names); err != nil {
		return err
	}
	var entries map[string]LocalRunsMode
	if err := json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	out := make(LocalRunsRepos, len(entries))
	for key, mode := range entries {
		canonical, err := unescKey(key)
		if err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
		if _, dup := out[canonical]; dup {
			return fmt.Errorf("the repository %q is named twice", canonical)
		}
		out[canonical] = mode
	}
	*m = out
	return nil
}

var localRunsMembers = carrierMembers(reflect.TypeOf(LocalRuns{}))

// decodeLocalRuns reads the block: a reader skips a member it does not know, a
// writer refuses it, and both refuse a mode that is none of the three.
func decodeLocalRuns(raw json.RawMessage, strict bool) (*LocalRuns, error) {
	names, err := objectMemberNames(raw)
	if err != nil {
		return nil, fmt.Errorf("projectpolicy: local_runs: %w", err)
	}
	if err := checkMemberNames("local_runs", names, localRunsMembers); err != nil {
		return nil, fmt.Errorf("projectpolicy: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if strict {
		dec.DisallowUnknownFields()
	}
	var l LocalRuns
	if err := dec.Decode(&l); err != nil {
		return nil, fmt.Errorf("projectpolicy: local_runs: %w", err)
	}
	if err := l.Valid(); err != nil {
		return nil, fmt.Errorf("projectpolicy: %w", err)
	}
	if l.Mode == "" && len(l.Repos) == 0 {
		return nil, nil
	}
	return &l, nil
}

// Valid refuses a mode that is none of the three and a repository key no lookup
// reaches.
func (l LocalRuns) Valid() error {
	if _, ok := localRunsRank[l.Mode]; !ok && l.Mode != "" {
		return fmt.Errorf("local_runs.mode %q: use off, no-secrets or all", l.Mode)
	}
	for repo, mode := range l.Repos {
		// repo_images' key rule: a key no lookup reaches would lose its tightening.
		if provider, path, ok := strings.Cut(repo, "/"); !ok || !task.ValidProvider(provider) || !canonicalRepoPath(path) {
			return fmt.Errorf("local_runs.repos[%s]: use <provider>/<owner>/<name>, as github/acme/app", repo)
		}
		if _, ok := localRunsRank[mode]; !ok {
			return fmt.Errorf("local_runs.repos[%s] %q: use off, no-secrets or all", repo, mode)
		}
	}
	return nil
}

// LocalRunsFor is the effective mode of the repository named canonically: the
// project's, tightened by the repository's own entry. A nil policy is off.
func (p *Policy) LocalRunsFor(repo string) LocalRunsMode {
	if p == nil || p.LocalRuns == nil || p.LocalRuns.Mode == "" {
		return LocalRunsOff
	}
	mode := p.LocalRuns.Mode
	if own, ok := p.LocalRuns.Repos[repo]; ok && localRunsRank[own] < localRunsRank[mode] {
		mode = own
	}
	return mode
}
