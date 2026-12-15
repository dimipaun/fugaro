package projectpolicy

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dimipaun/fugaro/internal/task"
)

// ConfigMirror is the one repository and folder the project's config may be
// mirrored to (D4098, R12). Like reports_commit it is the owner's word and
// lives only in the owner's own config and this node, never in a file a run or
// a launcher writes.
type ConfigMirror struct {
	Repo string `json:"repo,omitempty" yaml:"repo,omitempty"`
	Dir  string `json:"dir,omitempty" yaml:"dir,omitempty"`
}

// SetsNothing is the written empty block that takes a published mirror away.
func (m ConfigMirror) SetsNothing() bool { return m.Repo == "" && m.Dir == "" }

// ValidConfigMirror is the block's one rule, shared by the node's decode and
// the owner's config loader. The act's own refusals (.github/, .bitbucket) are
// the credentials service's, not the node's.
func ValidConfigMirror(m ConfigMirror) error {
	if strings.TrimSpace(m.Repo) == "" {
		return fmt.Errorf("projectpolicy: config_mirror.repo is required")
	}
	if _, err := task.CanonicalRepo(m.Repo); err != nil {
		return fmt.Errorf("projectpolicy: config_mirror.repo %q: %v (write owner/name)", m.Repo, err)
	}
	if err := ValidReportsCommitDir(m.Dir); err != nil {
		return fmt.Errorf("projectpolicy: config_mirror.dir %q must be relative to the repository root, with no .. component", m.Dir)
	}
	return nil
}

// decodeConfigMirror skips a member it does not know: a newer CLI writes the
// node and an older reader must not refuse the whole document for one key.
func decodeConfigMirror(raw json.RawMessage) (*ConfigMirror, error) {
	names, err := objectMemberNames(raw)
	if err != nil {
		return nil, fmt.Errorf("projectpolicy: config_mirror: %w", err)
	}
	// A case-folded twin would otherwise override the member the operator reads.
	if err := checkMemberNames("config_mirror", names, []string{"repo", "dir"}); err != nil {
		return nil, fmt.Errorf("projectpolicy: %w", err)
	}
	var out ConfigMirror
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("projectpolicy: config_mirror: %w", err)
	}
	var written map[string]json.RawMessage
	if err := json.Unmarshal(raw, &written); err == nil {
		for _, member := range []string{"repo", "dir"} {
			if mraw, ok := written[member]; ok && IsNull(mraw) {
				return nil, fmt.Errorf("projectpolicy: config_mirror.%s is null: write the value or leave it out", member)
			}
		}
	}
	if err := ValidConfigMirror(out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ConfigMirrorRepo is the destination repository in canonical form, "" when
// the node names none.
func (p *Policy) ConfigMirrorRepo() string {
	if p == nil || p.ConfigMirror == nil {
		return ""
	}
	c, err := task.CanonicalRepo(p.ConfigMirror.Repo)
	if err != nil {
		return ""
	}
	return c
}
