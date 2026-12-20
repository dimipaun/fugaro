package yamledit

import (
	"errors"

	"gopkg.in/yaml.v3"
)

// MaxInlinedNodes bounds what InlineAliasesInto may copy: far above any real
// config, far below what an alias bomb expands to.
const MaxInlinedNodes = 10000

// ErrAliasCycle and ErrAliasBudget are InlineAliasesInto's refusals; root is
// then left part inlined and the caller drops it rather than use it.
var (
	ErrAliasCycle  = errors.New("an alias contains itself")
	ErrAliasBudget = errors.New("the aliases expand too far")
)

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
