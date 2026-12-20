package config

import (
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/yamledit"
)

// The model grades are retired (docs/grade-engines, D4577): no type holds
// them, so the block is dropped before every strict decode — a repository's
// `model_grades` and the project layer's `defaults.model_grades` — and a file
// that still writes one loads. The tree a note is read from keeps the block,
// so the lifted key's note still names it (LiftedKeys).

// dropRetiredGradesNode removes key from m and reports whether it did. An
// alias elsewhere in root to an anchor inside the dropped value is replaced by
// a copy first, so the rest of the document still decodes; one that cannot be
// (a cycle, a bomb) leaves root unusable and reports false.
func dropRetiredGradesNode(root, m *yaml.Node, key string) bool {
	if m == nil || m.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if k := m.Content[i]; k.Kind == yaml.ScalarNode && k.Value == key {
			if yamledit.InlineAliasesInto(root, m.Content[i+1]) != nil {
				return false
			}
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return true
		}
	}
	return false
}

// mappingChild is the mapping under key in m, nil when there is none.
func mappingChild(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if k := m.Content[i]; k.Kind == yaml.ScalarNode && k.Value == key {
			return deref(m.Content[i+1])
		}
	}
	return nil
}

// dropRetiredGradesBytes is data without the grade block at path (one or two
// keys deep), and whether it had one. A document that is not a mapping is
// returned as it came, for the strict decode to refuse in its own words; so is
// one yaml.v3 will not decode (an alias cycle, excessive aliasing), which is
// probed before any alias is inlined.
func dropRetiredGradesBytes(data []byte, path ...string) ([]byte, bool) {
	var doc yaml.Node
	var probe any
	if yaml.Unmarshal(data, &probe) != nil || yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 {
		return data, false
	}
	m := doc.Content[0]
	for _, k := range path[:len(path)-1] {
		m = mappingChild(m, k)
	}
	if !dropRetiredGradesNode(doc.Content[0], m, path[len(path)-1]) {
		return data, false
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return data, false
	}
	return out, true
}

// dropRetiredGrades is tree without its top-level model_grades.
func dropRetiredGrades(tree map[string]any) map[string]any {
	if _, ok := tree["model_grades"]; !ok {
		return tree
	}
	out := copyTree(tree)
	delete(out, "model_grades")
	return out
}
