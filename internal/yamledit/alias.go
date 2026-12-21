package yamledit

import (
	"errors"

	"gopkg.in/yaml.v3"
)

// MaxInlinedNodes bounds what InlineAliasesInto may copy: far above any real
// retired block, far below what an alias bomb expands to.
const MaxInlinedNodes = 10000

// MaxExpandedNodes bounds a whole document read with its aliases and merge
// keys expanded: a written-out 41-workflow fugaro.yaml is about 13k lines,
// and a file at the bound costs a reader (the credentials service runs in
// 512Mi) well under a hundred megabytes.
const MaxExpandedNodes = 250_000

// ErrAliasCycle and ErrAliasBudget are the refusals of this file's walks;
// after InlineAliasesInto's, root is left part inlined and the caller drops it
// rather than use it.
var (
	ErrAliasCycle  = errors.New("a YAML alias contains itself")
	ErrAliasBudget = errors.New("YAML aliases expand too far")
)

// CheckAliases walks n with every alias (a merge key's too) followed, and
// refuses a cycle or more than budget nodes. yaml.v3's own decode does not
// refuse a merge key whose mapping holds itself (it skips a merged key the
// mapping sets), so a reader that expands merges asks this first.
func CheckAliases(n *yaml.Node, budget int) error {
	onPath := map[*yaml.Node]bool{}
	var walk func(n *yaml.Node) error
	walk = func(n *yaml.Node) error {
		if n == nil {
			return nil
		}
		if n.Kind == yaml.AliasNode {
			n = n.Alias
			if n == nil {
				return nil
			}
		}
		if onPath[n] {
			return ErrAliasCycle
		}
		if budget--; budget < 0 {
			return ErrAliasBudget
		}
		onPath[n] = true
		defer delete(onPath, n)
		for _, c := range n.Content {
			if err := walk(c); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(n)
}

// Expand is a copy of n with every alias replaced by what it points at and no
// anchor, so it marshals on its own; it refuses a cycle or more than budget
// nodes.
func Expand(n *yaml.Node, budget int) (*yaml.Node, error) {
	if n == nil {
		return nil, nil
	}
	return deepCopy(n, map[*yaml.Node]bool{}, &budget)
}

// InlineAliasesInto replaces every alias under root that points into sub with
// a copy of what it points to, so sub can be cut out of the document and the
// rest still decodes: an anchor defined inside sub would otherwise be an
// unknown anchor wherever the rest of the document uses it. It copies no
// more than MaxInlinedNodes nodes and refuses a cycle, because the documents
// it reads are anyone's (a repository's fugaro.yaml).
func InlineAliasesInto(root, sub *yaml.Node) error {
	inside := map[*yaml.Node]bool{}
	var mark func(n *yaml.Node)
	mark = func(n *yaml.Node) {
		if n == nil || inside[n] {
			return
		}
		inside[n] = true
		for _, c := range n.Content {
			mark(c)
		}
	}
	mark(sub)
	budget := MaxInlinedNodes
	var walk func(n *yaml.Node) error
	walk = func(n *yaml.Node) error {
		if n == nil || inside[n] {
			return nil
		}
		if n.Kind == yaml.AliasNode && inside[n.Alias] {
			c, err := deepCopy(n.Alias, map[*yaml.Node]bool{}, &budget)
			if err != nil {
				return err
			}
			*n = *c
			return nil
		}
		for _, c := range n.Content {
			if err := walk(c); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(root)
}

// deepCopy is n with every alias under it resolved and no anchor; onPath is
// the nodes being copied above this one, which an alias may not lead back to.
func deepCopy(n *yaml.Node, onPath map[*yaml.Node]bool, budget *int) (*yaml.Node, error) {
	for n.Kind == yaml.AliasNode {
		if n.Alias == nil || onPath[n] {
			return nil, ErrAliasCycle
		}
		onPath[n] = true
		defer delete(onPath, n)
		n = n.Alias
	}
	if onPath[n] {
		return nil, ErrAliasCycle
	}
	if *budget--; *budget < 0 {
		return nil, ErrAliasBudget
	}
	onPath[n] = true
	defer delete(onPath, n)
	c := *n
	c.Anchor = ""
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, k := range n.Content {
		var err error
		if c.Content[i], err = deepCopy(k, onPath, budget); err != nil {
			return nil, err
		}
	}
	return &c, nil
}

// ErrUnreadable is a decode that panicked: yaml.v3 panics, and does not
// recover, on a list or map used as a mapping key it hashes (a merge key's,
// decoded into `any`).
var ErrUnreadable = errors.New("cannot be read as YAML: a list or map is used as a key; write the key as a string")

// SafeDecode runs decode and turns a panic inside it into ErrUnreadable, so a
// hostile file is a refusal and never takes the process down.
func SafeDecode(decode func() error) (err error) {
	defer func() {
		if recover() != nil {
			err = ErrUnreadable
		}
	}()
	return decode()
}
