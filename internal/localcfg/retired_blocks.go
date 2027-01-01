package localcfg

import (
	"fmt"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/yamledit"
)

// RetiredEscalationKey is the ladder's settings block. A file an earlier
// release wrote still loads with it, whatever it holds: nothing reads it, and
// fugaro update removes it and says so.
const RetiredEscalationKey = "escalation"

// aliasRefusal is a fold's refusal of an alias into the block at key that
// the rest of the file uses and that cannot be written out (a cycle, a bomb).
func aliasRefusal(key string, err error) error {
	return fmt.Errorf("%s holds a cyclic or oversized YAML alias the file uses: write the values out (%w)", key, err)
}

// foldRetiredBlock takes the top-level block at key out of data before the
// strict decode and hands it back; nil when there is none. A document that is
// not the YAML this expects is returned as it came, for the typed decode to
// report; err is a block whose alias the rest of the file uses and the fold
// cannot write out.
func foldRetiredBlock(data []byte, key string) ([]byte, *yaml.Node, error) {
	var root yaml.Node
	if yaml.Unmarshal(data, &root) != nil || root.Kind != yaml.DocumentNode || len(root.Content) != 1 {
		return data, nil, nil
	}
	block := mappingValue(root.Content[0], key)
	if block == nil {
		return data, nil, nil
	}
	dropped, err := dropMappingKeys(root.Content[0], root.Content[0], key)
	if err != nil {
		return data, nil, aliasRefusal(key, err)
	}
	if !dropped {
		return data, nil, nil
	}
	out, err := yaml.Marshal(&root)
	if err != nil {
		return data, nil, nil
	}
	return out, block, nil
}

// dropMappingKeys removes keys from the mapping m, reporting whether any was
// there. An alias elsewhere in root to an anchor inside a dropped value is
// replaced by a copy first, so the rest of the document still decodes; one
// that cannot be (a cycle, a bomb) is an error, and root is then unusable.
// root's aliases are walked before any is inlined: a cycle or an expansion
// past the budget is refused before a copy is made. The walk, not a yaml.v3
// decode into `any`, which checks every pair of a mapping's keys and panics on
// a list used as a merged key.
func dropMappingKeys(root, m *yaml.Node, keys ...string) (bool, error) {
	dropped := false
	walked := false
	for i := 0; i+1 < len(m.Content); {
		if k := m.Content[i]; k.Kind == yaml.ScalarNode && slices.Contains(keys, k.Value) {
			if !walked {
				if err := yamledit.CheckAliases(root, yamledit.MaxExpandedNodes); err != nil {
					return false, err
				}
				walked = true
			}
			if err := yamledit.InlineAliasesInto(root, m.Content[i+1]); err != nil {
				return false, err
			}
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			dropped = true
			continue
		}
		i += 2
	}
	return dropped, nil
}
