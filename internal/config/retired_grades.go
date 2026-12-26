package config

import (
	"errors"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/configmerge"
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
// (a cycle, a bomb) is an error, and root is then unusable.
func dropRetiredGradesNode(root, m *yaml.Node, key string) (bool, error) {
	if m == nil || m.Kind != yaml.MappingNode {
		return false, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if k := m.Content[i]; k.Kind == yaml.ScalarNode && k.Value == key {
			// Walked before any copy: a cycle or an expansion past the budget
			// is refused before the inliner starts.
			if err := yamledit.CheckAliases(root, yamledit.MaxExpandedNodes); err != nil {
				return false, err
			}
			if err := yamledit.InlineAliasesInto(root, m.Content[i+1]); err != nil {
				return false, err
			}
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return true, nil
		}
	}
	return false, nil
}

// retiredGradesProblem is the refusal of a file whose dropped grades hold an
// alias the rest uses that cannot be written out, at path, or whose rest no
// render keeps.
func retiredGradesProblem(path string, err error) []Problem {
	if !errors.Is(err, yamledit.ErrAliasCycle) && !errors.Is(err, yamledit.ErrAliasBudget) {
		return []Problem{{Path: path, Message: "is retired and the file would not read back without it: delete it by hand"}}
	}
	return []Problem{{Path: path, Message: "holds a cyclic or oversized YAML alias the rest of the file uses: write the values out"}}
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
// keys deep), and whether it had one; err is the inliner's refusal of an alias
// into the block it cannot write out, or the render's of a document it would
// change. A document that is not a mapping is
// returned as it came, for the strict decode to refuse in its own words.
func dropRetiredGradesBytes(data []byte, path ...string) ([]byte, bool, error) {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 {
		return data, false, nil
	}
	m := doc.Content[0]
	for _, k := range path[:len(path)-1] {
		m = mappingChild(m, k)
	}
	if dropped, err := dropRetiredGradesNode(doc.Content[0], m, path[len(path)-1]); !dropped || err != nil {
		return data, false, err
	}
	// The writers' renderer: a plain render re-emits a folded scalar with a
	// more-indented line as another value.
	out, err := configmerge.Marshal(&doc)
	if err != nil {
		return data, false, err
	}
	return out, true, nil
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
