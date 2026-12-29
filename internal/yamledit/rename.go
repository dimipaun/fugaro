package yamledit

import (
	"bytes"

	"gopkg.in/yaml.v3"
)

// RenameKey renames the top-level key from to to where it stands: its value,
// its comments and every other byte stay as they were, and a nested key of the
// same name is not touched. A document without the key is returned unchanged,
// and one that writes both keys is refused (ReasonBothKeys), because only its
// author knows which of the two values is meant.
func RenameKey(src []byte, from, to string) ([]byte, error) {
	const op = "RenameKey"
	// Not open: its refusal of a tab in any line's indentation guards edits that
	// measure a block, and here only the key's own text moves.
	root, err := decodeOne(src)
	if err != nil {
		return src, withOp(err, op)
	}
	if root == nil {
		return src, nil
	}
	d := &doc{src: src, root: root, lines: newLineIndex(src)}
	if err := d.mappingHolding(op, root, ""); err != nil {
		return src, err
	}
	e, err := d.find(op, root, from, from)
	if err != nil || e == nil {
		return src, err
	}
	if mapValue(root, to) != nil {
		return src, refuse(op, from+", "+to, ReasonBothKeys)
	}
	if mergeKey(root) {
		return src, refuse(op, from, ReasonMergeKey)
	}
	start, end, err := d.keySpan(op, e.key)
	if err != nil {
		return src, err
	}
	name := renderKey(to)
	switch {
	case e.key.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0:
		name = renderValue(to, e.key.Style)
	case root.Style&yaml.FlowStyle != 0:
		name = renderFlowKey(to)
	}
	out := splice(src, start, end, []byte(name))
	e.key.Value = to
	if err := verified(op, []string{from}, out, func(after *yaml.Node) bool {
		return sameNode(root, resolve(after, nil))
	}); err != nil {
		return src, err
	}
	return out, nil
}

// keySpan returns the bytes a key is written in, its quotes included.
func (d *doc) keySpan(op string, key *yaml.Node) (int, int, error) {
	start, err := d.offset(key)
	if err != nil {
		return 0, 0, withOp(err, op)
	}
	rest := d.src[start:d.lines.contentEnd(d.lines.lineOf(start))]
	if len(rest) > 0 && bytes.IndexByte([]byte("&!*"), rest[0]) >= 0 {
		return 0, 0, refuse(op, key.Value, ReasonAnchorOrAlias)
	}
	n := 0
	switch {
	case key.Style&yaml.DoubleQuotedStyle != 0:
		n = quotedEnd(rest, '"', '\\')
	case key.Style&yaml.SingleQuotedStyle != 0:
		n = quotedEnd(rest, '\'', '\'')
	case bytes.HasPrefix(rest, []byte(key.Value)):
		n = len(key.Value)
	}
	if n == 0 {
		return 0, 0, refuse(op, key.Value, ReasonUnlocatable)
	}
	return start, start + n, nil
}
