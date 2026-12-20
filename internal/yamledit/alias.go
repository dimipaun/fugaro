package yamledit

import "gopkg.in/yaml.v3"

// InlineAliasesInto replaces every alias under root that points into sub with
// a copy of what it points to, so sub can be cut out of the document and the
// rest still decodes: an anchor defined inside sub would otherwise be an
// unknown anchor wherever the rest of the document uses it.
func InlineAliasesInto(root, sub *yaml.Node) {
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
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n == nil || inside[n] {
			return
		}
		if n.Kind == yaml.AliasNode && inside[n.Alias] {
			*n = *deepCopy(n.Alias)
			n.Anchor = ""
			return
		}
		for _, c := range n.Content {
			walk(c)
		}
	}
	walk(root)
}

func deepCopy(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	c := *n
	if n.Kind == yaml.AliasNode {
		return deepCopy(n.Alias)
	}
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, k := range n.Content {
		c.Content[i] = deepCopy(k)
	}
	c.Anchor = ""
	return &c
}
