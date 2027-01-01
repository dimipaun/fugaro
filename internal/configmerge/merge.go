package configmerge

import (
	"bytes"
	"errors"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// mergeRoot merges ours and theirs against the base document, keeping ours'
// own document fields (its head and foot comments).
func mergeRoot(bd, od, td *yaml.Node, res *Resolution) (*yaml.Node, []Conflict, error) {
	merged, conflicts, err := mergeMappings(nil, bd.Content[0], od.Content[0], td.Content[0], res)
	if err != nil {
		return nil, nil, err
	}
	out := *od
	out.Content = []*yaml.Node{merged}
	return &out, conflicts, nil
}

// mergeMappings merges three mapping nodes key by key. o is never nil; b and
// t may be, for a key only one side holds.
func mergeMappings(path []string, b, o, t *yaml.Node, res *Resolution) (*yaml.Node, []Conflict, error) {
	oKeys, oVals := mappingEntries(o)
	bKeys, bVals := mappingEntries(b)
	tKeys, tVals := mappingEntries(t)

	// Ours' order first, so the result reads as the document a person is
	// looking at; theirs' new keys after it; base's keys ours dropped last,
	// where the deletion stands unless theirs edited the key.
	order := make([]string, 0, len(oKeys)+len(tKeys)+len(bKeys))
	seen := make(map[string]bool, cap(order))
	for _, keys := range [][]string{oKeys, tKeys, bKeys} {
		for _, k := range keys {
			if !seen[k] {
				order = append(order, k)
				seen[k] = true
			}
		}
	}

	out := *o
	out.Content = nil
	var conflicts []Conflict
	for _, k := range order {
		val, cs, err := mergeValue(childPath(path, k), bVals[k], oVals[k], tVals[k], res)
		if err != nil {
			return nil, nil, err
		}
		conflicts = append(conflicts, cs...)
		if val == nil {
			continue
		}
		key := keyNodeOf(o, k)
		if key == nil {
			key = keyNodeOf(t, k)
		}
		if key == nil {
			key = keyNodeOf(b, k)
		}
		out.Content = append(out.Content, key, val)
	}
	return &out, conflicts, nil
}

// mergeValue merges one key's three values. A side that does not hold the key
// is nil. The result is nil for a key the merge deletes.
func mergeValue(path []string, b, o, t *yaml.Node, res *Resolution) (*yaml.Node, []Conflict, error) {
	switch {
	case nodeEqual(o, t):
		// Both sides hold the same value; ours' node keeps its comments.
		return copyNode(o), nil, nil
	case nodeEqual(o, b):
		// Ours is unchanged from the base, so theirs' value wins.
		return copyNode(t), nil, nil
	case nodeEqual(t, b):
		return copyNode(o), nil, nil
	}
	if isMapping(o) && isMapping(t) && (b == nil || b.Kind == yaml.MappingNode) {
		return mergeMappings(path, b, o, t, res)
	}
	if res != nil {
		if side, ok := res.side(path); ok {
			if side == SideTheirs {
				return copyNode(t), nil, nil
			}
			return copyNode(o), nil, nil
		}
	}
	return copyNode(o), []Conflict{{
		Path:   path,
		Base:   nodeText(b),
		Ours:   nodeText(o),
		Theirs: nodeText(t),
	}}, nil
}

func isMapping(n *yaml.Node) bool { return n != nil && n.Kind == yaml.MappingNode }

// NodeEqual is the merge's own answer to whether two values are the same, for
// a caller that must agree with it before it edits one side.
func NodeEqual(a, b *yaml.Node) bool { return nodeEqual(a, b) }

// nodeEqual compares two values by what they hold, ignoring comments: a
// change that only moves a comment is not a change of value. A nil node is a
// key the document does not hold.
func nodeEqual(a, b *yaml.Node) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Kind != b.Kind || a.Tag != b.Tag || a.Value != b.Value || len(a.Content) != len(b.Content) {
		return false
	}
	for i := range a.Content {
		if !nodeEqual(a.Content[i], b.Content[i]) {
			return false
		}
	}
	return true
}

// mappingEntries returns a mapping's keys in order and its values by key. A
// nil or non-mapping node has none.
func mappingEntries(n *yaml.Node) ([]string, map[string]*yaml.Node) {
	if !isMapping(n) {
		return nil, nil
	}
	keys := make([]string, 0, len(n.Content)/2)
	vals := make(map[string]*yaml.Node, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		keys = append(keys, n.Content[i].Value)
		vals[n.Content[i].Value] = n.Content[i+1]
	}
	return keys, vals
}

func keyNodeOf(n *yaml.Node, key string) *yaml.Node {
	if !isMapping(n) {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i]
		}
	}
	return nil
}

// Marshal renders a document node the way every writer of these documents
// does, so the merged bytes are the shape the readers expect. yaml re-emits
// some folded scalars (a more-indented line, a tab) with another value;
// written literal they read back as held. A block scalar that starts with a
// space or a blank line gets an indent that is wrong under a list item, so it
// is quoted. A render that would still change a value is refused.
func Marshal(doc *yaml.Node) ([]byte, error) {
	// Before any render or decode: both follow an alias as often as it is used.
	if err := yamledit.CheckAliases(doc, yamledit.MaxExpandedNodes); err != nil {
		return nil, err
	}
	out, err := yaml.Marshal(doc)
	var held any
	if err != nil || yamledit.SafeDecode(func() error { return doc.Decode(&held) }) != nil || readsAs(out, held) {
		return out, err
	}
	lit := copyNode(doc)
	restyleFolded(lit)
	if out, err = yaml.Marshal(lit); err != nil || readsAs(out, held) {
		return out, err
	}
	quoteBlankLed(lit)
	if out, err = yaml.Marshal(lit); err == nil && !readsAs(out, held) {
		err = errors.New("the merged config would not read back as written")
	}
	return out, err
}

func readsAs(doc []byte, want any) bool {
	var node yaml.Node
	var got any
	if yaml.Unmarshal(doc, &node) != nil || yamledit.CheckAliases(&node, yamledit.MaxExpandedNodes) != nil ||
		yamledit.SafeDecode(func() error { return node.Decode(&got) }) != nil {
		return false
	}
	x, err1 := yaml.Marshal(got)
	y, err2 := yaml.Marshal(want)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

func restyleFolded(n *yaml.Node) {
	if n.Style&yaml.FoldedStyle != 0 {
		n.Style = n.Style&^yaml.FoldedStyle | yaml.LiteralStyle
	}
	for _, c := range n.Content {
		restyleFolded(c)
	}
}

func quoteBlankLed(n *yaml.Node) {
	if n.Kind == yaml.ScalarNode && n.Style&yaml.LiteralStyle != 0 && (strings.HasPrefix(n.Value, " ") || strings.HasPrefix(n.Value, "\n")) {
		n.Style = yaml.DoubleQuotedStyle
	}
	for _, c := range n.Content {
		quoteBlankLed(c)
	}
}

// keyString spells a path the way a --ours=KEY flag names one key: the path's
// parts joined by dots, with a dot or backslash inside a part escaped by a
// backslash. A literal key "a.b" and the nested a -> b therefore keep
// different spellings, so one never resolves the other's conflict.
func keyString(path []string) string {
	var b strings.Builder
	for i, k := range path {
		if i > 0 {
			b.WriteByte('.')
		}
		for _, r := range k {
			if r == '.' || r == '\\' {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

// childPath extends path by one key without sharing the backing array with
// the caller's slice.
func childPath(path []string, key string) []string {
	out := make([]string, len(path)+1)
	copy(out, path)
	out[len(path)] = key
	return out
}

// holdsCredential looks at the scalars, not the marshaled text, where quoting
// could break a match.
func holdsCredential(n *yaml.Node) bool {
	return pluginwire.Redact(n.Value) != n.Value || slices.ContainsFunc(n.Content, holdsCredential)
}

// shownKey is keyString for a person: a part holding a credential is hidden.
func shownKey(path []string) string {
	shown := make([]string, len(path))
	for i, k := range path {
		shown[i] = pluginwire.Redact(k)
	}
	return keyString(shown)
}

// nodeText renders a value as one line, for a conflict or a change a person
// reads. A side that does not hold the key is the empty string, so a value a
// side does hold is never the empty string: an explicit null (`a:`) renders as
// null and an empty string (`a: ""`) as "".
func nodeText(n *yaml.Node) string {
	if n == nil {
		return ""
	}
	if holdsCredential(n) {
		return "<credential>"
	}
	if n.Kind == yaml.ScalarNode {
		if n.Value != "" {
			return n.Value
		}
		if n.Tag == "!!null" {
			return "null"
		}
		return `""`
	}
	out, err := yaml.Marshal(n)
	if err != nil {
		return n.Tag
	}
	return pluginwire.Redact(strings.Join(strings.Fields(string(out)), " "))
}

func copyNode(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	c := *n
	if len(n.Content) > 0 {
		c.Content = make([]*yaml.Node, len(n.Content))
		for i, child := range n.Content {
			c.Content[i] = copyNode(child)
		}
	}
	return &c
}

func (r *Resolution) side(path []string) (Side, bool) {
	if r == nil {
		return "", false
	}
	if s, ok := r.Keys[keyString(path)]; ok {
		return s, true
	}
	if r.All != "" {
		return r.All, true
	}
	return "", false
}

func diffMappings(path []string, b, o *yaml.Node, out *[]Change) {
	bKeys, bVals := mappingEntries(b)
	oKeys, oVals := mappingEntries(o)
	seen := make(map[string]bool, len(bKeys)+len(oKeys))
	order := make([]string, 0, len(bKeys)+len(oKeys))
	for _, keys := range [][]string{bKeys, oKeys} {
		for _, k := range keys {
			if !seen[k] {
				order = append(order, k)
				seen[k] = true
			}
		}
	}
	for _, k := range order {
		bv, ov := bVals[k], oVals[k]
		child := childPath(path, k)
		if isMapping(bv) && isMapping(ov) {
			diffMappings(child, bv, ov, out)
			continue
		}
		if nodeEqual(bv, ov) {
			continue
		}
		kind := ChangeChanged
		switch {
		case bv == nil:
			kind = ChangeAdded
		case ov == nil:
			kind = ChangeRemoved
		}
		*out = append(*out, Change{Path: child, Kind: kind, Base: nodeText(bv), Ours: nodeText(ov),
			Gained: itemsNotIn(ov, bv), Lost: itemsNotIn(bv, ov)})
	}
}

// itemsNotIn is the items of list a that list b does not hold, as nodeText.
func itemsNotIn(a, b *yaml.Node) []string {
	if a == nil || a.Kind != yaml.SequenceNode {
		return nil
	}
	var out []string
	for _, item := range a.Content {
		if b == nil || b.Kind != yaml.SequenceNode || !slices.ContainsFunc(b.Content, func(x *yaml.Node) bool { return nodeEqual(x, item) }) {
			out = append(out, nodeText(item))
		}
	}
	return out
}
