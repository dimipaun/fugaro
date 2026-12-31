// Package yamledit edits a YAML document without rewriting it.
//
// Every settings command writes into a file a person also edits by hand: the
// local project config, the local project-layer file, and a repository's
// fugaro.yaml. Reading such a file into a value and marshalling it back is
// lossy — comments, blank lines, key order, quoting style and anchors all go —
// and those documents decide where a repository's code may go and what a run
// may cost, so a lossy rewrite can turn a refusal into a permission (the F11
// failure, D790). The same edit is also the first thing a person sees in the
// diff of a settings command, and a diff that rewrites the whole file is one
// nobody can review.
//
// So this package parses with yaml.v3 only to find where the bytes of the
// target are, and splices bytes into the original text. Nothing else moves:
// comments, blank lines, ordering, quoting, indentation, line endings, anchors
// and any part of the document the edit does not have to rewrite stay
// byte-identical. Every operation then re-parses its own result and holds it
// against the intended change, and refuses the edit rather than return bytes it
// cannot vouch for.
//
// The operations are generic: a path of mapping keys, and sequence items.
// SetScalar, SetSequence, SetEmptyMapping, ExpandEmptyMapping, ClearFlow, RemoveKey,
// AddListItem, RemoveListItem, UpsertSeqItemByKey, UpsertSeqItemListByKey,
// RemoveSeqItemByKey, RemoveSeqItemFieldByKey and RenameKey return new bytes and
// never write a file. An operation that
// changes nothing returns the input unchanged, byte for byte — Changed tells
// that apart from a write of the same bytes — and a refusal returns the input
// unchanged with an error beside it, never a half-applied edit.
//
// A value is written as it stands unless YAML would read those bytes as
// something else, so the text of a setting and the type its schema gives that
// setting both survive the edit: `5` is written as the number, and a value that
// would read as a comment, a mapping or a sequence is quoted. Where the value
// goes decides what "something else" is — between braces `x, y` is two members
// and `}` ends the mapping — so a value on its way into a flow mapping is read
// back there before it is written without quotes. The quoting style of the
// value already in the document is kept, so a hand-written file does not lose
// the quotes its author chose.
//
// # What it refuses
//
// A refusal is an *Error naming the reason class; it never echoes document
// bytes, so a message can be logged or shown without leaking the values the
// file holds. The classes are:
//
//   - ReasonMultiDocument: the input holds more than one YAML document.
//     Rewriting one of them would change which document a reader sees.
//   - ReasonMergeKey: a key would be created in, or removed from, a mapping
//     that carries `<<`. There the meaning comes partly from another mapping,
//     so what a key resolves to cannot be read from these bytes. Replacing the
//     value of a key that is written explicitly is fine, merge key or not.
//   - ReasonTabIndentation: a line's indentation holds a tab (a tab inside a
//     block scalar's content is text, not indentation), which leaves the
//     column yaml.v3 reports with no byte offset to map to.
//   - ReasonFlowCollection: the edit would go inside, or would have to measure,
//     a flow collection this package cannot splice into. A flow mapping written
//     on one line can be: the value of one of its members is replaced, a member
//     is added to a mapping that already holds one, and a member is removed
//     with one of the separators around it, every other byte of the line
//     staying as it was written. Everything else about flow is refused rather
//     than re-formatted: a collection that runs across lines or holds a
//     comment, and a member whose own value is a collection. An empty `{}`
//     on its key's line holds nothing to splice around: an edit that walks
//     into `settings: {}` opens it as a block under the key, and one written
//     on the line below its key is refused. No edit is written inside a flow
//     sequence. SetEmptyMapping writes the empty mapping whole, and
//     ExpandEmptyMapping turns one back into the block spelling a member can
//     be written under. A flow collection an edit only removes along with the line that
//     holds it is fine, as long as it stays on one line. A flow collection
//     where a value would be replaced is this class; a block mapping or
//     sequence there is ReasonReplacesCollection.
//   - ReasonReplacesCollection: the value at the path is a mapping or a
//     sequence, which holds bytes and comments of its own. Replacing it with a
//     scalar would drop all of them, so the edit is refused; removing the key,
//     or writing a key inside it, are the edits that work instead. A mapping is
//     refused by the list writer too (UpsertSeqItemListByKey): it replaces a
//     list's items but has no way to turn a mapping into a list without losing
//     what is written in it.
//   - ReasonDuplicateKey: a key on the path is written twice, so which of the
//     two the edit changed would not be visible in the result.
//   - ReasonBothKeys: a key to rename is written beside one that already has the
//     new name.
//   - ReasonAnchorOrAlias: the node to change carries an anchor, is an alias,
//     or is written with a tag. Replacing it would drop that and leave any
//     `*alias` pointing at nothing.
//   - ReasonNotAMapping, ReasonNotASequence: the path crosses a node of the
//     wrong kind.
//   - ReasonBlockScalar: the value to rewrite is written as `|` or `>`, whose
//     extent the node's line and column do not give. A block scalar elsewhere
//     in the document is left alone.
//   - ReasonMultilineScalar: the value to rewrite runs across several lines,
//     for the same reason.
//   - ReasonEmptyPath, ReasonEmptyField, ReasonFieldIsKeyField: an empty path,
//     an empty key field, and an upsert given the key field among the fields to
//     write, which would rename the item it was told to look up.
//   - ReasonEmptyList: a list-valued field given no values. An empty block
//     sequence is written as a key with no value under it, which is a null and
//     not a list of nothing, so there are no bytes an edit could write for it.
//   - ReasonUnlocatable, ReasonMalformed, ReasonVerification: a node that does
//     not map back onto the text, a document yaml.v3 cannot parse, and — the
//     last guard — an edit whose result does not re-parse to the change that was
//     asked for. A `%YAML 1.2` directive is one of the unparsable ones, since
//     yaml.v3 reads that version as an incompatible document, and a `---` with
//     nothing under it is not a mapping: its document holds a null.
package yamledit

import (
	"bytes"
	"errors"
	"strings"

	"gopkg.in/yaml.v3"
)

// Reason is the class of a refusal. A refusal names its class, never the
// document's contents.
type Reason string

const (
	ReasonMultiDocument      Reason = "more than one YAML document"
	ReasonMergeKey           Reason = "a mapping on the path carries a merge key"
	ReasonTabIndentation     Reason = "a tab used for indentation"
	ReasonFlowCollection     Reason = "a flow collection the edit cannot splice into"
	ReasonReplacesCollection Reason = "a mapping or sequence the value would replace"
	ReasonDuplicateKey       Reason = "a key on the path is written twice"
	ReasonBothKeys           Reason = "both the old and the new key are written"
	ReasonAnchorOrAlias      Reason = "an anchor, alias or tag on the node to change"
	ReasonNotAMapping        Reason = "the path crosses a node that is not a mapping"
	ReasonNotASequence       Reason = "the path crosses a node that is not a sequence"
	ReasonBlockScalar        Reason = "a block scalar to rewrite"
	ReasonMultilineScalar    Reason = "a scalar written across several lines"
	ReasonEmptyPath          Reason = "an empty path"
	ReasonEmptyField         Reason = "an empty key field"
	ReasonEmptyList          Reason = "a list field with no values"
	ReasonFieldIsKeyField    Reason = "a field name that is the key field"
	ReasonUnlocatable        Reason = "a node that does not map back onto the text"
	ReasonMalformed          Reason = "a document that is not valid YAML"
	ReasonVerification       Reason = "an edit that did not re-parse to itself"
)

// Error is a refusal: the operation named nothing that could be changed safely.
// It carries the reason class and the path it was asked about, and never any of
// the document's bytes.
type Error struct {
	Op     string
	Path   string
	Reason Reason
}

func (e *Error) Error() string {
	msg := "yamledit: " + e.Op + ": " + string(e.Reason)
	if e.Path != "" {
		msg += " (at " + e.Path + ")"
	}
	return msg
}

// ReasonOf returns the reason class of a refusal, or "" for a nil error or one
// this package did not produce.
func ReasonOf(err error) Reason {
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return ""
}

// RemoveOptions are the choices a removal cannot make on its own.
type RemoveOptions struct {
	// DropEmptyParents also removes the key whose mapping or sequence the
	// removal leaves empty, and so on up to the root. Without it, removing the
	// last key of a nested mapping leaves that key written with no value, which
	// is how block style spells an empty mapping. Every key the cascade reaches
	// is held to the rules the named one was: an entry carrying an anchor, an
	// alias or a tag, or sitting in a mapping that carries `<<`, is refused
	// rather than taken along, and the whole edit is refused with it.
	DropEmptyParents bool
}

// Changed reports whether an edit changed the document. Every operation returns
// the input unchanged, byte for byte, when there is nothing to do, so a caller
// that has to tell "nothing to do" from "wrote the same bytes" asks this.
func Changed(before, after []byte) bool { return !bytes.Equal(before, after) }

// SetScalar sets path to a value, creating the mappings on the way that the
// document does not have yet. The value is quoted only when YAML needs it: it is
// written as it stands whenever those bytes read back as exactly this text as
// one scalar, so `5` is written as the number the file's schema expects and only
// a value YAML would read as something else (a comment, a nested mapping, a
// sequence, a trimmed string) is quoted. An existing value keeps its quoting
// style, and an edit that would write the bytes already there changes nothing.
// A value written as a mapping or a sequence is refused rather than replaced:
// those bytes, and the comments among them, are not this operation's to drop.
func SetScalar(src []byte, path []string, value string) ([]byte, error) {
	const op = "SetScalar"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	out, err := d.setScalar(op, path, value)
	if err != nil {
		return src, err
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		return scalarIs(resolve(root, path), value) && d.sameFlowSiblings(path, root)
	}); err != nil {
		return src, err
	}
	return out, nil
}

// SetEmptyMapping sets path to an empty mapping. `{}` is YAML's only spelling of
// one: block style has no empty form, and a key written with nothing after it is
// a null scalar and not a mapping. The mappings on the way are created the way
// SetScalar creates them, and a key the document does not carry is written
// `key: {}` where the mapping it belongs in ends.
//
// A value already there is replaced only when it is a block mapping, whose bytes
// and comments the empty mapping takes the place of — the key's own line and the
// comment block above it stay where the document wrote them, so the key keeps
// its place in the file. A value that is already the empty mapping is left
// alone, byte for byte. Every other shape is refused: a scalar and a sequence
// are RemoveKey's, and a flow collection with members is a shape this package
// does not splice into (ReasonFlowCollection).
func SetEmptyMapping(src []byte, path []string) ([]byte, error) {
	const op = "SetEmptyMapping"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	out, err := d.setEmpty(op, path, yaml.MappingNode, "{}")
	if err != nil {
		return src, err
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		v := resolve(root, path)
		return v != nil && v.Kind == yaml.MappingNode && len(v.Content) == 0
	}); err != nil {
		return src, err
	}
	return out, nil
}

// SetEmptySequence sets path to an empty sequence, `[]`, by SetEmptyMapping's
// rules with a block sequence in the block mapping's place. It is how a list
// that lost its last item stays a statement: a key written with no value is a
// null, which a reader cannot tell from a list never written.
func SetEmptySequence(src []byte, path []string) ([]byte, error) {
	const op = "SetEmptySequence"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	out, err := d.setEmpty(op, path, yaml.SequenceNode, "[]")
	if err != nil {
		return src, err
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		v := resolve(root, path)
		return v != nil && v.Kind == yaml.SequenceNode && len(v.Content) == 0
	}); err != nil {
		return src, err
	}
	return out, nil
}

// ExpandEmptyMapping rewrites the empty mapping at path as a key written with no
// value, which is block style's spelling of the same empty mapping. It is the
// edit that makes the key writable into again where an edit does not open it
// itself: `{}` on the line below its key, and AddListItem, which needs a key
// it can open a block under. Nothing else
// moves — the key's line and the comment block above it stay where they were —
// and a value that is not the empty mapping, an absent key included, is left
// alone.
func ExpandEmptyMapping(src []byte, path []string) ([]byte, error) {
	const op = "ExpandEmptyMapping"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	out, err := d.expandEmptyMapping(op, path)
	if err != nil {
		return src, err
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		// The post-condition is the absence of the shape, not the presence of a
		// particular one: an edit that found nothing to expand writes nothing,
		// and the value it left is a block mapping, a scalar or no value at all.
		v := resolve(root, path)
		return v == nil || v.Kind != yaml.MappingNode || len(v.Content) != 0
	}); err != nil {
		return src, err
	}
	return out, nil
}

// ClearFlow takes away the flow collection at path and leaves its key with no
// value, so a caller can write the members again in block style where the entry
// stands: the key's line, the comment after the value and the comments above it
// stay. Any other value, an absent key included, is left alone.
func ClearFlow(src []byte, path []string) ([]byte, error) {
	const op = "ClearFlow"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	out, err := d.clearFlow(op, path, func(*yaml.Node) bool { return true })
	if err != nil {
		return src, err
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		v := resolve(root, path)
		return v == nil || v.Style&yaml.FlowStyle == 0
	}); err != nil {
		return src, err
	}
	return out, nil
}

// SetSequence replaces the value at path with a block sequence of items, in
// order, repeats kept: where AddListItem appends one value and skips one that is
// already there, this writes the whole list a caller asked for, and a value the
// list holds twice is written twice. The mappings on the way are created the way
// SetScalar creates them, so a path the document does not carry yet is written
// as nested mappings ending in `key:` with the items under it.
//
// The value replaced may be a scalar or a block sequence. A scalar's own line is
// kept — its key, its comment and the comment block above it — and the items go
// on the lines below it; a block sequence's items are replaced where they stand,
// the key's line and the comment above it untouched. A value that is a mapping
// is refused rather than emptied (ReasonReplacesCollection), and so is a flow
// collection, which this package does not splice a block sequence into
// (ReasonFlowCollection). A key written with no value takes the items under it,
// and an empty list is refused: block style has no bytes for one
// (ReasonEmptyList).
func SetSequence(src []byte, path []string, items []string) ([]byte, error) {
	const op = "SetSequence"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	if len(items) == 0 {
		return src, refuse(op, pathString(path), ReasonEmptyList)
	}
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	if d, err = d.openEmptySequence(op, path); err != nil {
		return src, err
	}
	out, err := d.setSequence(op, path, items)
	if err != nil {
		return src, err
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		return seqItemsAre(resolve(root, path), items)
	}); err != nil {
		return src, err
	}
	return out, nil
}

// RemoveKey removes the key at path and its value. The comment lines directly
// above the key go with it, but only while they sit there with no blank line
// between — a blank line ends what the comments below it belong to — and never a
// block that reaches the file's first line, which is the file's own header
// rather than a note about the key below it.
func RemoveKey(src []byte, path []string) ([]byte, error) {
	return RemoveKeyWithOptions(src, path, RemoveOptions{})
}

// RemoveKeyWithOptions removes the key at path, with the choices
// RemoveOptions names.
func RemoveKeyWithOptions(src []byte, path []string, opts RemoveOptions) ([]byte, error) {
	const op = "RemoveKey"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	out, err := d.removeKey(op, path, opts)
	if err != nil {
		return src, err
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		return resolve(root, path) == nil && d.sameFlowSiblings(path, root) && sameWithout(resolve(d.root, nil), resolve(root, nil), path)
	}); err != nil {
		return src, err
	}
	return out, nil
}

// sameWithout reports whether after is before with the entry at path cut out
// and every other node reading as it did. A splice can leave a block's tail
// behind (a trailing comment, the end of a wrapped quoted scalar), which the
// sibling above swallows or which becomes keys of its own. A mapping the cut
// emptied reads back as a null, or is gone with its key (DropEmptyParents).
func sameWithout(before, after *yaml.Node, path []string) bool {
	if before == nil {
		// An empty or comments-only document unmarshals to a zero node, not nil.
		return after == nil || after.Kind == 0
	}
	if len(path) == 0 || before.Kind != yaml.MappingNode {
		return sameNode(before, after)
	}
	if after == nil || after.Kind != yaml.MappingNode {
		// A document left with no node at all unmarshals to a zero one.
		emptied := after == nil || after.Kind == 0 || after.Kind == yaml.ScalarNode && after.Tag == "!!null"
		return emptied && len(before.Content) == 2 && before.Content[0].Value == path[0] &&
			(len(path) == 1 || sameWithout(before.Content[1], nil, path[1:]))
	}
	j := 0
	for i := 0; i+1 < len(before.Content); i += 2 {
		k, v := before.Content[i], before.Content[i+1]
		onPath := k.Value == path[0]
		if onPath && len(path) == 1 {
			continue
		}
		if j+1 >= len(after.Content) || !sameNode(k, after.Content[j]) {
			// A parent the cut emptied went with it.
			if onPath && sameWithout(v, nil, path[1:]) {
				continue
			}
			return false
		}
		if onPath && !sameWithout(v, after.Content[j+1], path[1:]) || !onPath && !sameNode(v, after.Content[j+1]) {
			return false
		}
		j += 2
	}
	return j == len(after.Content)
}

// AddListItem appends a scalar to the sequence at path, creating the sequence
// when the document does not have it. A value that is already an item of the
// sequence is left alone.
func AddListItem(src []byte, path []string, value string) ([]byte, error) {
	const op = "AddListItem"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	if d, err = d.openEmptySequence(op, path); err != nil {
		return src, err
	}
	out, err := d.addItem(op, path, value)
	if err != nil {
		return src, err
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		return listHas(resolve(root, path), value)
	}); err != nil {
		return src, err
	}
	return out, nil
}

// RemoveListItem removes the first scalar item equal to value, and only that
// one: a value written twice loses one of its items, not both. A value the
// sequence does not hold is left alone.
func RemoveListItem(src []byte, path []string, value string) ([]byte, error) {
	return RemoveListItemWithOptions(src, path, value, RemoveOptions{})
}

// RemoveListItemWithOptions removes a sequence item, with the choices
// RemoveOptions names.
func RemoveListItemWithOptions(src []byte, path []string, value string, opts RemoveOptions) ([]byte, error) {
	const op = "RemoveListItem"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	if v := resolve(d.root, path); v != nil && v.Kind == yaml.SequenceNode && len(v.Content) == 0 {
		return src, nil
	}
	out, err := d.removeItem(op, path, value, opts)
	if err != nil {
		return src, err
	}
	before := countItems(resolve(d.root, path), value)
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		after := countItems(resolve(root, path), value)
		return after == before || after == before-1
	}); err != nil {
		return src, err
	}
	return out, nil
}

// UpsertSeqItemByKey sets fields on the item of a sequence of mappings whose
// keyField holds keyValue, and appends that item when the sequence does not
// have it yet. The item's own fields are written in a fixed order, so the same
// edit always writes the same bytes. An upsert given no fields writes nothing
// and returns the document unchanged, but it still reads the document: the path
// is walked, and refused where it cannot be walked, as it is for every other
// edit.
func UpsertSeqItemByKey(src []byte, path []string, keyField, keyValue string, fields map[string]string) ([]byte, error) {
	const op = "UpsertSeqItemByKey"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	if keyField == "" {
		return src, refuse(op, pathString(path), ReasonEmptyField)
	}
	if _, ok := fields[keyField]; ok {
		return src, refuse(op, pathString(path), ReasonFieldIsKeyField)
	}
	if len(fields) == 0 {
		// Nothing to write, but the document and the path are still read: an
		// upsert whose document this package cannot edit, or whose path is not
		// a path of mappings down to a sequence, is refused the way the removal
		// side refuses it, rather than reported as a no-op that succeeded.
		d, err := open(op, src)
		if err != nil {
			return src, err
		}
		chain, found, err := d.walk(op, path)
		if err != nil || !found {
			return src, err
		}
		if _, err := d.sequenceAt(op, path, chain[len(chain)-1]); err != nil {
			return src, err
		}
		return src, nil
	}
	out := src
	for _, field := range sortedKeys(fields) {
		next, err := upsertField(op, out, path, keyField, keyValue, field, fields[field])
		if err != nil {
			return src, err
		}
		out = next
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		item := keyedItem(resolve(root, path), keyField, keyValue)
		if item == nil {
			return false
		}
		for field, want := range fields {
			if !scalarIs(mapValue(item, field), want) {
				return false
			}
		}
		return true
	}); err != nil {
		return src, err
	}
	return out, nil
}

// RenameSeqItem rewrites the key of the item whose keyField holds from, which
// no upsert may: the item keeps its place, its other fields and their lines.
func RenameSeqItem(src []byte, path []string, keyField, from, to string) ([]byte, error) {
	const op = "RenameSeqItem"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	if keyField == "" {
		return src, refuse(op, pathString(path), ReasonEmptyField)
	}
	// An upsert would write an item the sequence does not hold.
	if gone, err := RemoveSeqItemByKey(src, path, keyField, from); err == nil && !Changed(src, gone) {
		return src, nil
	}
	out, err := upsertField(op, src, path, keyField, from, keyField, to)
	if err != nil {
		return src, err
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		seq := resolve(root, path)
		return keyedItem(seq, keyField, to) != nil && keyedItem(seq, keyField, from) == nil
	}); err != nil {
		return src, err
	}
	return out, nil
}

// UpsertSeqItemListByKey sets a LIST-valued field on the item of a sequence of
// mappings whose keyField holds keyValue: the item is written whole with the
// field when the sequence does not have it, the field is written beside the
// fields the item already carries when it does not have that one yet, and the
// list is replaced where it stands when it does — so the item keeps its place,
// its other fields and their lines, and the field keeps the comment block above
// it, the comment beside its key and whatever trails its last item. A comment
// written between the items themselves goes with them: the list the caller
// asked for replaces that one whole.
//
// UpsertSeqItemByKey writes scalar fields only, and a field whose value is a
// list of its own — a pool's members — has no writer there: this is that half.
// The list is written as a block sequence, one item per line, which is the shape
// a reader of the file expects and the shape this package's other writers
// produce. A field written in flow style is refused rather than replaced, the
// way every other collection this package cannot splice into is
// (ReasonFlowCollection), and so is a sequence item that is not a mapping: an
// item this operation cannot write a field into is one it must not write an item
// beside.
func UpsertSeqItemListByKey(src []byte, path []string, keyField, keyValue, field string, values []string) ([]byte, error) {
	const op = "UpsertSeqItemListByKey"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	if keyField == "" || field == "" {
		return src, refuse(op, pathString(path), ReasonEmptyField)
	}
	if field == keyField {
		return src, refuse(op, pathString(path), ReasonFieldIsKeyField)
	}
	if len(values) == 0 {
		return src, refuse(op, pathString(path), ReasonEmptyList)
	}
	out, err := upsertListField(op, src, path, keyField, keyValue, field, values)
	if err != nil {
		return src, err
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		item := keyedItem(resolve(root, path), keyField, keyValue)
		if item == nil {
			return false
		}
		v := mapValue(item, field)
		if v == nil || v.Kind != yaml.SequenceNode || len(v.Content) != len(values) {
			return false
		}
		for i, want := range values {
			if !scalarIs(v.Content[i], want) {
				return false
			}
		}
		return true
	}); err != nil {
		return src, err
	}
	return out, nil
}

// UpsertSeqItemMapByKey sets a MAPPING-valued field on the item of a sequence of
// mappings whose keyField holds keyValue: the item is written whole with the
// field when the sequence does not have it, the field is written beside the
// fields the item already carries when it does not have that one yet, and the
// mapping's own keys are written where the field stands when it does — so the
// item keeps its place, its other fields and their lines, and the field keeps
// the comment block above its key, the comment beside it and whatever trails its
// last key's line.
//
// UpsertSeqItemByKey writes scalar fields only, UpsertSeqItemListByKey a field
// whose value is a list of scalars, and UpsertSeqItemItemsByKey a field whose
// value is a list of mappings; a field whose value is a mapping of its own — a
// pool's `principal`, a kind and an id under one key — is none of the three, and
// this is that quarter. The mapping is written as a block mapping, one key per
// line, which is the shape a reader of the file expects and the shape this
// package's other writers produce.
//
// A field written in flow style — `{}` and `{kind: person, id: x}` alike — a
// sequence item that is not a mapping, and a field whose value is a scalar or a
// list rather than a mapping are refused rather than half-written
// (ReasonFlowCollection, ReasonNotAMapping, ReasonNotASequence,
// ReasonReplacesCollection). The refusals are the list writer's own, on the same
// shapes and for the same reason: the edit would have to measure bytes inside a
// collection whose delimiters it does not own.
func UpsertSeqItemMapByKey(src []byte, path []string, keyField, keyValue, field string, keys map[string]string) ([]byte, error) {
	const op = "UpsertSeqItemMapByKey"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	if keyField == "" || field == "" {
		return src, refuse(op, pathString(path), ReasonEmptyField)
	}
	if field == keyField {
		return src, refuse(op, pathString(path), ReasonFieldIsKeyField)
	}
	if len(keys) == 0 {
		return src, refuse(op, pathString(path), ReasonEmptyList)
	}
	out, err := upsertMapField(op, src, path, keyField, keyValue, field, keys)
	if err != nil {
		return src, err
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		item := keyedItem(resolve(root, path), keyField, keyValue)
		if item == nil {
			return false
		}
		m := mapValue(item, field)
		if m == nil || m.Kind != yaml.MappingNode || len(m.Content) != 2*len(keys) {
			return false
		}
		for k, want := range keys {
			if !scalarIs(mapValue(m, k), want) {
				return false
			}
		}
		return true
	}); err != nil {
		return src, err
	}
	return out, nil
}

// SeqItem is one item of a NESTED sequence of mappings: a field whose value is
// a sequence of mappings rather than of scalars, which is the one shape
// UpsertSeqItemByKey and UpsertSeqItemListByKey do not reach. The layer file's
// `defaults.rigor.areas` has it — an area keyed on name, its level beside it,
// and its `members` a sequence of `{repo, paths}` — and it is the shape
// docs/repo-override-rulings/contract-migrate.md carries in LayerItem.Items.
//
// It nests: an item's own field may hold items again, which is what the shape
// allows rather than what any layer file uses today.
type SeqItem struct {
	// KeyField is the field the item's sequence is addressed by, and Key its
	// value.
	KeyField string
	Key      string
	// Fields are the item's scalar fields, by name.
	Fields map[string]string
	// Lists are the item's fields whose value is a sequence of scalars.
	Lists map[string][]string
	// Items are the item's fields whose value is a sequence of mappings, each
	// written the way this item is.
	Items map[string][]SeqItem
}

// UpsertSeqItemItemsByKey sets a field whose value is a sequence of MAPPINGS on
// the item of a sequence of mappings whose keyField holds keyValue: the item is
// written whole with the field when the sequence does not have it, the field is
// written beside the fields the item already carries when it does not have that
// one yet, and the sequence of mappings is replaced where it stands when it does.
// It is UpsertSeqItemListByKey's shape one level deeper — that operation writes a
// list of scalars, and a member of a project area is a mapping — and it keeps the
// same promises: the item keeps its place, its other fields and their lines, and
// the field keeps the comment above its key and whatever trails its last item.
//
// An item already under a nested key is written where it stands rather than
// doubled, so a second update converges; the nested sequence itself is replaced
// whole, so an item the caller does not name is dropped rather than merged.
// A field written in flow style, a sequence item that is not a mapping, and a
// nested list asked for with no items are refused rather than half-written
// (ReasonFlowCollection, ReasonNotAMapping, ReasonEmptyList).
func UpsertSeqItemItemsByKey(src []byte, path []string, keyField, keyValue, field string, items []SeqItem) ([]byte, error) {
	const op = "UpsertSeqItemItemsByKey"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	if keyField == "" || field == "" {
		return src, refuse(op, pathString(path), ReasonEmptyField)
	}
	if field == keyField {
		return src, refuse(op, pathString(path), ReasonFieldIsKeyField)
	}
	if err := checkSeqItems(op, path, items); err != nil {
		return src, err
	}
	out, err := upsertItemsField(op, src, path, keyField, keyValue, field, items)
	if err != nil {
		return src, err
	}
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		item := keyedItem(resolve(root, path), keyField, keyValue)
		if item == nil {
			return false
		}
		return seqIs(mapValue(item, field), items)
	}); err != nil {
		return src, err
	}
	return out, nil
}

// checkSeqItems refuses a nested sequence the writer cannot state: a list asked
// for with nothing in it has no bytes (an empty block sequence is a key with no
// value under it, which is a null and not a list of nothing), and an item with no
// key field is one no reader could find again.
func checkSeqItems(op string, path []string, items []SeqItem) error {
	if len(items) == 0 {
		return refuse(op, pathString(path), ReasonEmptyList)
	}
	for _, it := range items {
		if it.KeyField == "" {
			return refuse(op, pathString(path), ReasonEmptyField)
		}
		for _, v := range it.Lists {
			if len(v) == 0 {
				return refuse(op, pathString(path), ReasonEmptyList)
			}
		}
		if len(it.Items) > 0 {
			if err := checkSeqItems(op, path, nestedItems(it)); err != nil {
				return err
			}
		}
	}
	return nil
}

// nestedItems is every item one level under it, in one slice: the walk
// checkSeqItems and the verification share.
func nestedItems(it SeqItem) []SeqItem {
	var out []SeqItem
	for _, f := range sortedItemKeys(it.Items) {
		out = append(out, it.Items[f]...)
	}
	return out
}

// seqIs reports whether n is the sequence of mappings items describes: every
// item's keyField holds its key, its scalars are written beside it and its lists
// and nested items are there in full. It is the whole of what the caller asked
// for, read back off the bytes the operation wrote.
func seqIs(n *yaml.Node, items []SeqItem) bool {
	if n == nil || n.Kind != yaml.SequenceNode || len(n.Content) != len(items) {
		return false
	}
	for i, it := range items {
		m := n.Content[i]
		if m.Kind != yaml.MappingNode || !scalarIs(mapValue(m, it.KeyField), it.Key) {
			return false
		}
		for f, want := range it.Fields {
			if !scalarIs(mapValue(m, f), want) {
				return false
			}
		}
		for f, want := range it.Lists {
			v := mapValue(m, f)
			if v == nil || v.Kind != yaml.SequenceNode || len(v.Content) != len(want) {
				return false
			}
			for j, s := range want {
				if !scalarIs(v.Content[j], s) {
					return false
				}
			}
		}
		for _, f := range sortedItemKeys(it.Items) {
			if !seqIs(mapValue(m, f), it.Items[f]) {
				return false
			}
		}
	}
	return true
}

// RemoveSeqItemByKey removes the item of a sequence of mappings whose keyField
// holds keyValue, and only that one: a key value written twice loses one of its
// items, not both. A sequence that does not hold it is left alone.
func RemoveSeqItemByKey(src []byte, path []string, keyField, keyValue string) ([]byte, error) {
	return RemoveSeqItemByKeyWithOptions(src, path, keyField, keyValue, RemoveOptions{})
}

// RemoveSeqItemByKeyWithOptions removes a keyed item, with the choices
// RemoveOptions names.
func RemoveSeqItemByKeyWithOptions(src []byte, path []string, keyField, keyValue string, opts RemoveOptions) ([]byte, error) {
	const op = "RemoveSeqItemByKey"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	if keyField == "" {
		return src, refuse(op, pathString(path), ReasonEmptyField)
	}
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	out, err := d.removeKeyedItem(op, path, keyField, keyValue, opts)
	if err != nil {
		return src, err
	}
	before := len(keyedItems(resolve(d.root, path), keyField, keyValue))
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		after := len(keyedItems(resolve(root, path), keyField, keyValue))
		return after == before || after == before-1
	}); err != nil {
		return src, err
	}
	return out, nil
}

// RemoveSeqItemFieldByKey removes one key from the mapping of the item of a
// sequence of mappings whose keyField holds keyValue, and only that one: a key
// value written twice loses the field of one of its items, not both. field is a
// path inside the item, so a key nested under another — a catalog entry's
// source.branch — is named as the elements it is.
//
// It is RemoveKey's edit on a mapping no path reaches: an item of a sequence is
// found by its key field rather than walked to, so the key removed inside it is
// named relative to the item. A sequence that does not hold the key value, and
// an item that does not carry the field, are left alone — the document comes
// back byte for byte, which is what Changed tells from a write of the same
// bytes.
func RemoveSeqItemFieldByKey(src []byte, path []string, keyField, keyValue string, field []string) ([]byte, error) {
	const op = "RemoveSeqItemFieldByKey"
	if err := checkPath(op, path); err != nil {
		return src, err
	}
	if keyField == "" {
		return src, refuse(op, pathString(path), ReasonEmptyField)
	}
	if err := checkPath(op, field); err != nil {
		return src, err
	}
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	out, err := d.removeItemField(op, path, keyField, keyValue, field)
	if err != nil {
		return src, err
	}
	// The post-condition is the field's absence, held against whether it was
	// written at all: an edit that found nothing to remove writes nothing, and
	// the field it left is the one that was there.
	before := resolve(keyedItem(resolve(d.root, path), keyField, keyValue), field) != nil
	if err := verified(op, path, out, func(root *yaml.Node) bool {
		item := keyedItem(resolve(root, path), keyField, keyValue)
		if item == nil {
			return !before
		}
		return resolve(item, field) == nil
	}); err != nil {
		return src, err
	}
	return out, nil
}

// setScalar walks path, creating the mappings it does not find, and writes the
// value at the end of it.
func (d *doc) setScalar(op string, path []string, value string) ([]byte, error) {
	if d.root == nil {
		return d.openRoot(chain(path, 0, d.step, scalarLeaf(value))), nil
	}
	cur := d.root
	for i := 0; i < len(path)-1; i++ {
		out, next, done, err := d.descend(op, cur, path, i, scalarLeaf(value))
		if err != nil {
			return nil, err
		}
		if done {
			return out, nil
		}
		cur = next
	}
	if err := d.mappingHolding(op, cur, pathString(path)); err != nil {
		return nil, err
	}
	return d.setKey(op, cur, path[len(path)-1], value, pathString(path))
}

// descend goes one mapping deeper along path, or writes out the rest of the
// path when the document stops here.
func (d *doc) descend(op string, cur *yaml.Node, path []string, i int, leaf leafOf) ([]byte, *yaml.Node, bool, error) {
	here := pathString(path[:i+1])
	if err := d.expectMapping(op, cur, here); err != nil {
		return nil, nil, true, err
	}
	e, err := d.find(op, cur, path[i], here)
	if err != nil {
		return nil, nil, true, err
	}
	if e == nil {
		if mergeKey(cur) {
			return nil, nil, true, refuse(op, here, ReasonMergeKey)
		}
		out, err := d.appendBlock(op, cur, chain(path[i:], d.entryIndent(cur), d.step, leaf))
		return out, nil, true, err
	}
	if e.value.Kind == yaml.AliasNode {
		return nil, nil, true, refuse(op, here, ReasonAnchorOrAlias)
	}
	empty, err := d.emptyValue(e.value)
	if err != nil {
		return nil, nil, true, withOp(err, op)
	}
	if empty {
		indent := d.entryIndent(cur) + d.step
		out, err := d.openChild(op, e, chain(path[i+1:], indent, d.step, leaf))
		return out, nil, true, err
	}
	// `{}` holds no member to splice around: its two bytes go and the block
	// opens under the key, as under one written with no value
	// (ExpandEmptyMapping). A flow mapping with members keeps its refusal.
	if v := e.value; v.Kind == yaml.MappingNode && v.Style&yaml.FlowStyle != 0 && len(v.Content) == 0 {
		if err := d.anchorFree(op, e, here); err != nil {
			return nil, nil, true, err
		}
		colon, err := d.keyColon(op, e, here)
		if err != nil {
			return nil, nil, true, err
		}
		start, err := d.offset(v)
		if err != nil {
			return nil, nil, true, withOp(err, op)
		}
		// Braces on one line with nothing between them: a comment after them
		// stays on the key's line.
		end := start + 1
		for end < len(d.src) && (d.src[end] == ' ' || d.src[end] == '\t') {
			end++
		}
		if v.Line != e.key.Line || end >= len(d.src) || d.src[start] != '{' || d.src[end] != '}' {
			return nil, nil, true, refuse(op, here, ReasonFlowCollection)
		}
		end++
		// The later offset first, so the earlier one still holds.
		out, err := d.openChild(op, e, chain(path[i+1:], d.entryIndent(cur)+d.step, d.step, leaf))
		if err != nil {
			return nil, nil, true, err
		}
		return splice(out, colon+1, end, nil), nil, true, nil
	}
	return nil, e.value, false, nil
}

// setKey writes one key of an existing mapping, which is a flow mapping when
// the document wrote it as one.
func (d *doc) setKey(op string, m *yaml.Node, key, value, path string) ([]byte, error) {
	if m.Style&yaml.FlowStyle != 0 {
		return d.setFlowKey(op, m, key, value, path)
	}
	e, err := d.find(op, m, key, path)
	if err != nil {
		return nil, err
	}
	if e == nil {
		if mergeKey(m) {
			return nil, refuse(op, path, ReasonMergeKey)
		}
		line := indentOf(d.entryIndent(m)) + renderKey(key) + ": " + renderValue(value, 0)
		return d.appendBlock(op, m, []string{line})
	}
	return d.setEntryValue(op, e, value, path)
}

// setEntryValue replaces a scalar — or, for a key written with no value, fills
// one in — and refuses an entry whose value is a collection: a mapping or a
// sequence is written with bytes and comments of its own, and splicing a scalar
// over it would drop them.
func (d *doc) setEntryValue(op string, e *entry, value, path string) ([]byte, error) {
	if err := d.anchorFree(op, e, path); err != nil {
		return nil, err
	}
	v := e.value
	empty, err := d.emptyValue(v)
	if err != nil {
		return nil, withOp(err, op)
	}
	if empty {
		off, err := d.offset(v)
		if err != nil {
			return nil, withOp(err, op)
		}
		return splice(d.src, off, off, []byte(" "+renderValue(value, 0))), nil
	}
	if v.Kind == yaml.ScalarNode {
		start, end, err := d.valueSpan(op, v)
		if err != nil {
			return nil, err
		}
		want := []byte(renderValue(value, v.Style))
		if bytes.Equal(d.src[start:end], want) {
			return d.src, nil
		}
		return splice(d.src, start, end, want), nil
	}
	if v.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, path, ReasonFlowCollection)
	}
	return nil, refuse(op, path, ReasonReplacesCollection)
}

// setSequence walks path, creating the mappings it does not find, and writes the
// items as a block sequence at the end of it.
func (d *doc) setSequence(op string, path []string, items []string) ([]byte, error) {
	leaf := sequenceLeaf(items)
	if d.root == nil {
		return d.openRoot(chain(path, 0, d.step, leaf)), nil
	}
	cur := d.root
	for i := 0; i < len(path)-1; i++ {
		out, next, done, err := d.descend(op, cur, path, i, leaf)
		if err != nil {
			return nil, err
		}
		if done {
			return out, nil
		}
		cur = next
	}
	last := path[len(path)-1]
	here := pathString(path)
	// The mapping the key is written in must be a block mapping: a block sequence
	// has no bytes to splice inside a flow mapping, and a step through one is
	// refused the way every other edit refuses it.
	if err := d.expectMapping(op, cur, here); err != nil {
		return nil, err
	}
	e, err := d.find(op, cur, last, here)
	if err != nil {
		return nil, err
	}
	if e == nil {
		if mergeKey(cur) {
			return nil, refuse(op, here, ReasonMergeKey)
		}
		return d.appendBlock(op, cur, chain(path[len(path)-1:], d.entryIndent(cur), d.step, leaf))
	}
	if err := d.anchorFree(op, e, here); err != nil {
		return nil, err
	}
	if empty, err := d.emptyValue(e.value); err != nil {
		return nil, withOp(err, op)
	} else if empty {
		return d.openChild(op, e, listValueLines(d.entryIndent(cur), d.step, items))
	}
	v := e.value
	if v.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, here, ReasonFlowCollection)
	}
	if v.Kind == yaml.ScalarNode {
		return d.replaceScalarWithList(op, e, cur, here, items)
	}
	if v.Kind == yaml.MappingNode {
		return nil, refuse(op, here, ReasonReplacesCollection)
	}
	// A block sequence's items are replaced where they stand: the key's own line,
	// its comment and the comment block above it stay, and the replacement runs
	// from the first item's line to the last item's written text, so whatever
	// trails that text on its line stays where it was.
	end, err := d.sequenceEnd(op, v)
	if err != nil {
		return nil, err
	}
	first, err := d.offset(v.Content[0])
	if err != nil {
		return nil, withOp(err, op)
	}
	start := d.lines.start(d.lines.lineOf(first))
	return splice(d.src, start, end, []byte(strings.Join(listValueLines(d.entryIndent(cur), d.step, items), d.eol))), nil
}

// sequenceEnd returns the offset just past the last item's written text, which
// is where a block sequence being replaced ends. It is nodeEnd's walk with one
// shape added: a block scalar — the item a multi-line command is written as
// (R2, D3952) — whose extent nodeEnd refuses to measure because the node's line
// and column do not give it, but whose last line a scan of the indentation does.
// A one-item list holding such a scalar is the shape a repository's own
// `build`/`test` is written in, so replacing it must work.
func (d *doc) sequenceEnd(op string, n *yaml.Node) (int, error) {
	if n.Kind == yaml.ScalarNode && n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		return d.blockScalarEnd(op, n)
	}
	if (n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode) &&
		n.Style&yaml.FlowStyle == 0 && len(n.Content) > 0 {
		return d.sequenceEnd(op, n.Content[len(n.Content)-1])
	}
	return d.nodeEnd(op, n)
}

// blockScalarEnd returns the offset just past a block scalar's last content
// line. yaml.v3 gives the indicator's line and column but not the block's
// extent, so the block is measured from the indentation of its content: the
// first non-blank line after the indicator, when it is indented past the
// indicator's own line, sets the content's indentation, and the first non-blank
// line indented under it ends the block. Measuring from the content rather than
// the indicator keeps a comment indented between the two — its indentation over
// the indicator's, under the content's — out of the block, where it is a
// comment the document keeps. A blank line inside the block is skipped, so a
// trailing one is not taken for content; an empty block ends at its indicator.
func (d *doc) blockScalarEnd(op string, n *yaml.Node) (int, error) {
	start, err := d.offset(n)
	if err != nil {
		return 0, withOp(err, op)
	}
	line := d.lines.lineOf(start)
	base := leadingSpaces(d.src[d.lines.start(line):d.lines.contentEnd(line)])
	end := d.lines.contentEnd(line)
	content := 0
	for line++; line <= d.lines.count(); line++ {
		ls, le := d.lines.start(line), d.lines.contentEnd(line)
		text := d.src[ls:le]
		if len(bytes.TrimSpace(text)) == 0 {
			continue
		}
		indent := leadingSpaces(text)
		if content == 0 {
			if indent <= base {
				break
			}
			content = indent
		}
		if indent < content {
			break
		}
		end = le
	}
	return end, nil
}

// replaceScalarWithList rewrites a scalar value as a block sequence on the lines
// below its key, keeping the key's line: the comment beside the key stays where
// it was, and so does the comment block above it, because neither is the scalar's
// to drop. A value written as a block scalar or across several lines is refused
// by valueSpan rather than measured.
func (d *doc) replaceScalarWithList(op string, e *entry, m *yaml.Node, path string, items []string) ([]byte, error) {
	start, end, err := d.valueSpan(op, e.value)
	if err != nil {
		return nil, err
	}
	lineEnd := d.lines.contentEnd(d.lines.lineOf(end))
	tail := d.src[end:lineEnd]
	comment := string(tail[len(plainComment(tail)):])
	lines := strings.Join(listValueLines(d.entryIndent(m), d.step, items), d.eol)
	if comment != "" {
		return splice(d.src, start, lineEnd, []byte(comment+d.eol+lines)), nil
	}
	colon, err := d.keyColon(op, e, path)
	if err != nil {
		return nil, err
	}
	return splice(d.src, colon+1, lineEnd, []byte(d.eol+lines)), nil
}

// sequenceLeaf renders `key:` with the items as a block sequence under it, the
// shape a path this package creates ends in.
func sequenceLeaf(items []string) leafOf {
	return func(key string, indent, step int) []string {
		return append([]string{indentOf(indent) + renderKey(key) + ":"}, listValueLines(indent, step, items)...)
	}
}

// seqItemsAre reports whether n is a block sequence of exactly these scalars, in
// order: the whole of what SetSequence was asked for, read back off the bytes it
// wrote, repeats included.
func seqItemsAre(n *yaml.Node, items []string) bool {
	if n == nil || n.Kind != yaml.SequenceNode || len(n.Content) != len(items) {
		return false
	}
	for i, want := range items {
		if !scalarIs(n.Content[i], want) {
			return false
		}
	}
	return true
}

// setEmpty walks path, creating the mappings it does not find, and writes the
// empty collection lit, of kind, at the end of it.
func (d *doc) setEmpty(op string, path []string, kind yaml.Kind, lit string) ([]byte, error) {
	if d.root == nil {
		return d.openRoot(chain(path, 0, d.step, emptyLeaf(lit))), nil
	}
	cur := d.root
	for i := 0; i < len(path)-1; i++ {
		out, next, done, err := d.descend(op, cur, path, i, emptyLeaf(lit))
		if err != nil {
			return nil, err
		}
		if done {
			return out, nil
		}
		cur = next
	}
	if err := d.mappingHolding(op, cur, pathString(path)); err != nil {
		return nil, err
	}
	return d.setEmptyEntry(op, cur, path[len(path)-1], pathString(path), kind, lit)
}

// setEmptyEntry writes one key of an existing mapping as an empty collection.
func (d *doc) setEmptyEntry(op string, m *yaml.Node, key, path string, kind yaml.Kind, lit string) ([]byte, error) {
	if m.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, path, ReasonFlowCollection)
	}
	e, err := d.find(op, m, key, path)
	if err != nil {
		return nil, err
	}
	if e == nil {
		if mergeKey(m) {
			return nil, refuse(op, path, ReasonMergeKey)
		}
		line := indentOf(d.entryIndent(m)) + renderKey(key) + ": " + lit
		return d.appendBlock(op, m, []string{line})
	}
	if err := d.anchorFree(op, e, path); err != nil {
		return nil, err
	}
	v := e.value
	if v.Kind == kind && len(v.Content) == 0 {
		// A `{}` already: nothing to write, and the caller's Changed tells that
		// apart from a write of the same bytes.
		return d.src, nil
	}
	if v.Kind != kind || v.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, path, ReasonReplacesCollection)
	}
	// Everything the value wrote goes, and nothing else does: the key's line,
	// the comment block above it, the key's own place in the file and the line
	// break that closes its last line all stay, so what is left is the key, its
	// colon and the empty mapping.
	colon, err := d.keyColon(op, e, path)
	if err != nil {
		return nil, err
	}
	end, err := d.nodeEnd(op, v)
	if err != nil {
		return nil, err
	}
	return splice(d.src, colon+1, d.lines.contentEnd(d.lines.lineOf(end)), []byte(" "+lit)), nil
}

// expandEmptyMapping rewrites the empty mapping at path as a key written with no
// value, which is block style's spelling of the same empty mapping and the shape
// an item can be written under.
func (d *doc) expandEmptyMapping(op string, path []string) ([]byte, error) {
	return d.expandEmpty(op, path, yaml.MappingNode)
}

// openEmptySequence is the document with a `[]` at path written as a key with
// no value, which is the shape an item can be written under.
func (d *doc) openEmptySequence(op string, path []string) (*doc, error) {
	if d.root == nil || resolve(d.root, path) == nil {
		return d, nil
	}
	out, err := d.expandEmpty(op, path, yaml.SequenceNode)
	if err != nil {
		return nil, err
	}
	return open(op, out)
}

func (d *doc) expandEmpty(op string, path []string, kind yaml.Kind) ([]byte, error) {
	return d.clearFlow(op, path, func(v *yaml.Node) bool { return v.Kind == kind && len(v.Content) == 0 })
}

// clearFlow removes the flow collection at path that match accepts, and nothing
// after it on its line.
func (d *doc) clearFlow(op string, path []string, match func(*yaml.Node) bool) ([]byte, error) {
	chain, found, err := d.walk(op, path)
	if err != nil || !found {
		return d.src, err
	}
	e := chain[len(chain)-1].e
	if err := d.anchorFree(op, e, pathString(path)); err != nil {
		return nil, err
	}
	v := e.value
	if v.Style&yaml.FlowStyle == 0 || !match(v) {
		return d.src, nil
	}
	// Inside `{...}` there is no line below the key to open a block on.
	if err := d.expectMapping(op, chain[len(chain)-1].parent, pathString(path)); err != nil {
		return nil, err
	}
	colon, err := d.keyColon(op, e, pathString(path))
	if err != nil {
		return nil, err
	}
	start, err := d.offset(v)
	if err != nil {
		return nil, withOp(err, op)
	}
	end, err := d.flowClose(op, start)
	if err != nil {
		return nil, err
	}
	var gap []byte
	if end < len(d.src) && d.src[end] == '#' {
		gap = []byte(" ") // `key:#` would read as a longer key
	}
	return splice(d.src, colon+1, end, gap), nil
}

// keyColon returns the offset of the `:` that ends the key of an entry, which is
// where the entry's value begins. A key is quoted or plain, and a plain one ends
// at the first `:` followed by a space, a tab or the line's end — the rule YAML
// itself splits `key: value` on, so a key that carries a colon of its own is
// measured the way the reader measures it.
func (d *doc) keyColon(op string, e *entry, path string) (int, error) {
	start, err := d.offset(e.key)
	if err != nil {
		return 0, withOp(err, op)
	}
	rest := d.src[start:d.lines.contentEnd(d.lines.lineOf(start))]
	end := 0
	switch {
	case e.key.Style&yaml.DoubleQuotedStyle != 0:
		end = quotedEnd(rest, '"', '\\')
	case e.key.Style&yaml.SingleQuotedStyle != 0:
		end = quotedEnd(rest, '\'', '\'')
	default:
		for i := 0; i < len(rest); i++ {
			if rest[i] != ':' {
				continue
			}
			if i+1 == len(rest) || rest[i+1] == ' ' || rest[i+1] == '\t' {
				end = i
				break
			}
		}
	}
	for end < len(rest) && (rest[end] == ' ' || rest[end] == '\t') {
		end++
	}
	if end >= len(rest) || rest[end] != ':' {
		return 0, refuse(op, path, ReasonUnlocatable)
	}
	return start + end, nil
}

// removeKey removes the entry at path, and with it whatever RemoveOptions asks
// for.
func (d *doc) removeKey(op string, path []string, opts RemoveOptions) ([]byte, error) {
	chain, found, err := d.walk(op, path)
	if err != nil || !found {
		return d.src, err
	}
	target := chain[len(chain)-1]
	if mergeKey(target.parent) {
		return nil, refuse(op, pathString(path), ReasonMergeKey)
	}
	if err := d.anchorFree(op, target.e, pathString(path)); err != nil {
		return nil, err
	}
	var start, end int
	if target.parent.Style&yaml.FlowStyle != 0 {
		start, end, err = d.flowMemberSpan(op, target.parent, target.e)
	} else {
		start, end, err = d.entrySpan(op, target.e)
	}
	if err != nil {
		return nil, err
	}
	if start, end, err = d.dropEmptyMappings(op, pathString(path), chain, start, end, opts); err != nil {
		return nil, err
	}
	return splice(d.src, start, end, nil), nil
}

// dropEmptyMappings extends a removal to the keys whose mappings it leaves
// empty, and on up to the root, when RemoveOptions asks for it. Every key the
// cascade reaches is held to the rules the named one was: an entry carrying an
// anchor, an alias or a tag, or sitting in a mapping that carries `<<`, is
// refused rather than taken along, and the whole edit is refused with it.
func (d *doc) dropEmptyMappings(op, path string, chain []step, start, end int, opts RemoveOptions) (int, int, error) {
	if !opts.DropEmptyParents {
		return start, end, nil
	}
	for i := len(chain) - 1; i > 0 && len(chain[i].parent.Content) == 2; i-- {
		up := chain[i-1]
		if err := d.expandable(op, up, path); err != nil {
			return 0, 0, err
		}
		var err error
		if start, end, err = d.entrySpan(op, up.e); err != nil {
			return 0, 0, err
		}
	}
	return start, end, nil
}

// addItem appends to the sequence at path, writing the sequence when the
// document does not have it.
func (d *doc) addItem(op string, path []string, value string) ([]byte, error) {
	if d.root == nil {
		return d.openRoot(chain(path, 0, d.step, listLeaf(value))), nil
	}
	cur := d.root
	for i := 0; i < len(path)-1; i++ {
		out, next, done, err := d.descend(op, cur, path, i, listLeaf(value))
		if err != nil {
			return nil, err
		}
		if done {
			return out, nil
		}
		cur = next
	}
	last := path[len(path)-1]
	here := pathString(path)
	if err := d.expectMapping(op, cur, here); err != nil {
		return nil, err
	}
	e, err := d.find(op, cur, last, here)
	if err != nil {
		return nil, err
	}
	if e == nil {
		if mergeKey(cur) {
			return nil, refuse(op, here, ReasonMergeKey)
		}
		indent := d.entryIndent(cur)
		return d.appendBlock(op, cur, []string{
			indentOf(indent) + renderKey(last) + ":",
			indentOf(indent+d.step) + "- " + renderValue(value, 0),
		})
	}
	if err := d.anchorFree(op, e, here); err != nil {
		return nil, err
	}
	if empty, err := d.emptyValue(e.value); err != nil {
		return nil, withOp(err, op)
	} else if empty {
		indent := d.entryIndent(cur) + d.step
		return d.openChild(op, e, []string{indentOf(indent) + "- " + renderValue(value, 0)})
	}
	seq := e.value
	if seq.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, here, ReasonFlowCollection)
	}
	if seq.Kind != yaml.SequenceNode {
		return nil, refuse(op, here, ReasonNotASequence)
	}
	if listHas(seq, value) {
		return d.src, nil
	}
	indent, err := d.itemIndent(seq)
	if err != nil {
		return nil, err
	}
	off, err := d.blockEnd(op, seq)
	if err != nil {
		return nil, err
	}
	return splice(d.src, off, off, []byte(d.eol+indentOf(indent)+"- "+renderValue(value, 0))), nil
}

// removeItem removes one item of the sequence at path.
func (d *doc) removeItem(op string, path []string, value string, opts RemoveOptions) ([]byte, error) {
	chain, found, err := d.walk(op, path)
	if err != nil || !found {
		return d.src, err
	}
	target := chain[len(chain)-1]
	if err := d.anchorFree(op, target.e, pathString(path)); err != nil {
		return nil, err
	}
	seq, err := d.sequenceAt(op, path, target)
	if err != nil || seq == nil {
		return d.src, err
	}
	index := -1
	for i, item := range seq.Content {
		if item.Kind == yaml.ScalarNode && item.Value == value {
			index = i
			break
		}
	}
	if index < 0 {
		return d.src, nil
	}
	start, end, err := d.itemSpan(op, seq.Content[index])
	if err != nil {
		return nil, err
	}
	if start, end, err = d.dropEmptySequence(op, pathString(path), chain, seq, start, end, opts); err != nil {
		return nil, err
	}
	return splice(d.src, start, end, nil), nil
}

// removeKeyedItem removes the item of a sequence of mappings that keyField
// identifies.
func (d *doc) removeKeyedItem(op string, path []string, keyField, keyValue string, opts RemoveOptions) ([]byte, error) {
	chain, found, err := d.walk(op, path)
	if err != nil || !found {
		return d.src, err
	}
	target := chain[len(chain)-1]
	if err := d.anchorFree(op, target.e, pathString(path)); err != nil {
		return nil, err
	}
	seq, err := d.sequenceAt(op, path, target)
	if err != nil || seq == nil {
		return d.src, err
	}
	item := keyedItem(seq, keyField, keyValue)
	if item == nil {
		return d.src, nil
	}
	start, end, err := d.itemSpan(op, item)
	if err != nil {
		return nil, err
	}
	if start, end, err = d.dropEmptySequence(op, pathString(path), chain, seq, start, end, opts); err != nil {
		return nil, err
	}
	return splice(d.src, start, end, nil), nil
}

// removeItemField removes one key from the mapping of a keyed sequence item.
// The item is found the way every other edit of one finds it (keyedItem), and
// what comes out of it is removeKey's own splice: the flow member span where the
// mapping is written in flow style, the block entry span otherwise, with the
// comment lines above the key when it has them. The refusals are removeKey's
// too, and they name the field rather than the sequence, because the field is
// what the caller asked about.
//
// A mapping the field's path does not reach is not an error: the field is simply
// not written, and a removal that finds nothing to remove writes nothing.
func (d *doc) removeItemField(op string, path []string, keyField, keyValue string, field []string) ([]byte, error) {
	chain, found, err := d.walk(op, path)
	if err != nil || !found {
		return d.src, err
	}
	seq, err := d.sequenceAt(op, path, chain[len(chain)-1])
	if err != nil || seq == nil {
		return d.src, err
	}
	m := keyedItem(seq, keyField, keyValue)
	if m == nil {
		return d.src, nil
	}
	for _, key := range field[:len(field)-1] {
		if m = mapValue(m, key); m == nil || m.Kind != yaml.MappingNode {
			return d.src, nil
		}
	}
	e, err := d.find(op, m, field[len(field)-1], pathString(field))
	if err != nil {
		return nil, err
	}
	if e == nil {
		return d.src, nil
	}
	if mergeKey(m) {
		return nil, refuse(op, pathString(field), ReasonMergeKey)
	}
	if err := d.anchorFree(op, e, pathString(field)); err != nil {
		return nil, err
	}
	var start, end int
	if m.Style&yaml.FlowStyle != 0 {
		start, end, err = d.flowMemberSpan(op, m, e)
	} else {
		start, end, err = d.entrySpan(op, e)
	}
	if err != nil {
		return nil, err
	}
	return splice(d.src, start, end, nil), nil
}

// sequenceAt returns the sequence an entry holds. A key written with no value
// holds no sequence, which is not an error: there is simply nothing to remove.
func (d *doc) sequenceAt(op string, path []string, target step) (*yaml.Node, error) {
	v := target.e.value
	if empty, err := d.emptyValue(v); err != nil {
		return nil, withOp(err, op)
	} else if empty {
		return nil, nil
	}
	if v.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, pathString(path), ReasonFlowCollection)
	}
	if v.Kind != yaml.SequenceNode {
		return nil, refuse(op, pathString(path), ReasonNotASequence)
	}
	return v, nil
}

// dropEmptySequence extends a removal to the key that held the sequence when
// the item removed was its last, and on up while a mapping is left empty.
func (d *doc) dropEmptySequence(op, path string, chain []step, seq *yaml.Node, start, end int, opts RemoveOptions) (int, int, error) {
	if !opts.DropEmptyParents || len(seq.Content) != 1 {
		return start, end, nil
	}
	last := len(chain) - 1
	if err := d.expandable(op, chain[last], path); err != nil {
		return 0, 0, err
	}
	start, end, err := d.entrySpan(op, chain[last].e)
	if err != nil {
		return 0, 0, err
	}
	for i := last; i > 0 && len(chain[i].parent.Content) == 2; i-- {
		up := chain[i-1]
		if err := d.expandable(op, up, path); err != nil {
			return 0, 0, err
		}
		if start, end, err = d.entrySpan(op, up.e); err != nil {
			return 0, 0, err
		}
	}
	return start, end, nil
}

// upsertField applies one field of an upsert: the item is written whole when
// the sequence does not have it, and otherwise the field is set on the item
// that is already there.
func upsertField(op string, src []byte, path []string, keyField, keyValue, field, value string) ([]byte, error) {
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	if d.root == nil {
		fields := map[string]string{field: value}
		return d.openRoot(chain(path, 0, d.step, itemLeaf(keyField, keyValue, fields))), nil
	}
	cur := d.root
	leaf := itemLeaf(keyField, keyValue, map[string]string{field: value})
	for i := 0; i < len(path)-1; i++ {
		out, next, done, err := d.descend(op, cur, path, i, leaf)
		if err != nil {
			return nil, err
		}
		if done {
			return out, nil
		}
		cur = next
	}
	last := path[len(path)-1]
	here := pathString(path)
	if err := d.expectMapping(op, cur, here); err != nil {
		return nil, err
	}
	e, err := d.find(op, cur, last, here)
	if err != nil {
		return nil, err
	}
	if e == nil {
		if mergeKey(cur) {
			return nil, refuse(op, here, ReasonMergeKey)
		}
		indent := d.entryIndent(cur)
		lines := []string{indentOf(indent) + renderKey(last) + ":"}
		return d.appendBlock(op, cur, append(lines,
			indentOf(indent+d.step)+"- "+renderKey(keyField)+": "+renderValue(keyValue, 0),
			indentOf(indent+d.step+2)+renderKey(field)+": "+renderValue(value, 0)))
	}
	if err := d.anchorFree(op, e, here); err != nil {
		return nil, err
	}
	if empty, err := d.emptyValue(e.value); err != nil {
		return nil, withOp(err, op)
	} else if empty {
		indent := d.entryIndent(cur) + d.step
		return d.openChild(op, e, []string{
			indentOf(indent) + "- " + renderKey(keyField) + ": " + renderValue(keyValue, 0),
			indentOf(indent+2) + renderKey(field) + ": " + renderValue(value, 0),
		})
	}
	seq := e.value
	if seq.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, here, ReasonFlowCollection)
	}
	if seq.Kind != yaml.SequenceNode {
		return nil, refuse(op, here, ReasonNotASequence)
	}
	item := keyedItem(seq, keyField, keyValue)
	if item == nil {
		indent, err := d.itemIndent(seq)
		if err != nil {
			return nil, err
		}
		off, err := d.blockEnd(op, seq)
		if err != nil {
			return nil, err
		}
		return splice(d.src, off, off, []byte(d.eol+
			indentOf(indent)+"- "+renderKey(keyField)+": "+renderValue(keyValue, 0)+d.eol+
			indentOf(indent+2)+renderKey(field)+": "+renderValue(value, 0))), nil
	}
	return d.setKey(op, item, field, value, pathString(append(append([]string{}, path...), field)))
}

// upsertListField applies one list-valued field of an upsert, in the three
// places it can land: the key the sequence hangs from written from nothing, the
// item written with the field, and the field replaced on the item that already
// carries it.
func upsertListField(op string, src []byte, path []string, keyField, keyValue, field string, values []string) ([]byte, error) {
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	leaf := listItemLeaf(keyField, keyValue, field, values)
	if d.root == nil {
		return d.openRoot(chain(path, 0, d.step, leaf)), nil
	}
	cur := d.root
	for i := 0; i < len(path)-1; i++ {
		out, next, done, err := d.descend(op, cur, path, i, leaf)
		if err != nil {
			return nil, err
		}
		if done {
			return out, nil
		}
		cur = next
	}
	last := path[len(path)-1]
	here := pathString(path)
	if err := d.expectMapping(op, cur, here); err != nil {
		return nil, err
	}
	e, err := d.find(op, cur, last, here)
	if err != nil {
		return nil, err
	}
	if e == nil {
		if mergeKey(cur) {
			return nil, refuse(op, here, ReasonMergeKey)
		}
		return d.appendBlock(op, cur, chain(path[len(path)-1:], d.entryIndent(cur), d.step, leaf))
	}
	if err := d.anchorFree(op, e, here); err != nil {
		return nil, err
	}
	if empty, err := d.emptyValue(e.value); err != nil {
		return nil, withOp(err, op)
	} else if empty {
		indent := d.entryIndent(cur) + d.step
		return d.openChild(op, e, itemListLines(indent, d.step, keyField, keyValue, field, values))
	}
	seq := e.value
	if seq.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, here, ReasonFlowCollection)
	}
	if seq.Kind != yaml.SequenceNode {
		return nil, refuse(op, here, ReasonNotASequence)
	}
	for _, it := range seq.Content {
		if it.Kind != yaml.MappingNode {
			return nil, refuse(op, here, ReasonNotAMapping)
		}
	}
	indent, err := d.itemIndent(seq)
	if err != nil {
		return nil, err
	}
	if mergeKey(cur) {
		return nil, refuse(op, here, ReasonMergeKey)
	}
	item := keyedItem(seq, keyField, keyValue)
	if item == nil {
		off, err := d.blockEnd(op, seq)
		if err != nil {
			return nil, err
		}
		return splice(d.src, off, off, []byte(d.eol+
			strings.Join(itemListLines(indent, d.step, keyField, keyValue, field, values), d.eol))), nil
	}
	if item.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, here, ReasonFlowCollection)
	}
	at := pathString(append(append([]string{}, path...), field))
	fe, err := d.find(op, item, field, at)
	if err != nil {
		return nil, err
	}
	fieldIndent := d.entryIndent(item)
	if fe == nil {
		off, err := d.blockEnd(op, item)
		if err != nil {
			return nil, err
		}
		return splice(d.src, off, off, []byte(d.eol+strings.Join(listLines(fieldIndent, d.step, field, values), d.eol))), nil
	}
	if err := d.anchorFree(op, fe, at); err != nil {
		return nil, err
	}
	if fe.value.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, at, ReasonFlowCollection)
	}
	// The list's own items are replaced, and no more than they: the field's key
	// line stays as the document wrote it — the comment beside it with it — and
	// so does the comment block above the key, which belongs to the file rather
	// than to the list. The replacement starts where the first item's line does
	// and ends where the last item's written text does, so whatever follows that
	// text on its line, a trailing comment above all, stays where it was; the
	// line break is no part of it either, because the document's own is still
	// there.
	list := fe.value
	empty, err := d.emptyValue(list)
	if err != nil {
		return nil, withOp(err, op)
	}
	if empty {
		// The key is written with nothing under it: the items go in under the
		// key it already has, which openChild writes after the key's own line —
		// its comment, if the document put one beside it, above them.
		return d.openChild(op, fe, listValueLines(fieldIndent, d.step, values))
	}
	if list.Kind == yaml.SequenceNode {
		end, err := d.nodeEnd(op, list)
		if err != nil {
			return nil, err
		}
		first, err := d.offset(list.Content[0])
		if err != nil {
			return nil, withOp(err, op)
		}
		start := d.lines.start(d.lines.lineOf(first))
		return splice(d.src, start, end, []byte(strings.Join(listValueLines(fieldIndent, d.step, values), d.eol))), nil
	}
	// A field written with no list yet — a scalar the caller is retyping — has
	// no item lines to replace: the whole entry goes, its own comment block with
	// it, because the entry is what the list takes the place of. A MAPPING is
	// not that: it holds bytes and comments a list could only drop, and the
	// scalar sibling refuses the same shape for the same reason
	// (ReasonReplacesCollection), so this writer refuses it too rather than
	// silently emptying it.
	if list.Kind == yaml.MappingNode {
		return nil, refuse(op, at, ReasonReplacesCollection)
	}
	start, end, err := d.entrySpan(op, fe)
	if err != nil {
		return nil, err
	}
	repl := []byte(strings.Join(listLines(fieldIndent, d.step, field, values), d.eol))
	// The span ends where the field's own last line does, its line break
	// included when the document had one there; the line break is the one byte
	// of it a replacement has to give back, or the file would end — or run on —
	// without it.
	if end > 0 && d.src[end-1] == '\n' {
		repl = append(repl, d.eol...)
	}
	return splice(d.src, start, end, repl), nil
}

// upsertItemsField applies one sequence-of-mappings field of an upsert, in the
// same three places upsertListField's list can land: the key the sequence hangs
// from written from nothing, the item written with the field, and the field
// replaced on the item that already carries it. It differs from that walker in
// one thing only — what the items' lines are — which is the reason the two are
// two functions rather than one with a renderer argument: every refusal, every
// span and every comment the entries keep is the same code path in both.
func upsertItemsField(op string, src []byte, path []string, keyField, keyValue, field string, items []SeqItem) ([]byte, error) {
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	leaf := itemsLeaf(keyField, keyValue, field, items)
	if d.root == nil {
		return d.openRoot(chain(path, 0, d.step, leaf)), nil
	}
	cur := d.root
	for i := 0; i < len(path)-1; i++ {
		out, next, done, err := d.descend(op, cur, path, i, leaf)
		if err != nil {
			return nil, err
		}
		if done {
			return out, nil
		}
		cur = next
	}
	last := path[len(path)-1]
	here := pathString(path)
	if err := d.expectMapping(op, cur, here); err != nil {
		return nil, err
	}
	e, err := d.find(op, cur, last, here)
	if err != nil {
		return nil, err
	}
	if e == nil {
		if mergeKey(cur) {
			return nil, refuse(op, here, ReasonMergeKey)
		}
		return d.appendBlock(op, cur, chain(path[len(path)-1:], d.entryIndent(cur), d.step, leaf))
	}
	if err := d.anchorFree(op, e, here); err != nil {
		return nil, err
	}
	if empty, err := d.emptyValue(e.value); err != nil {
		return nil, withOp(err, op)
	} else if empty {
		indent := d.entryIndent(cur) + d.step
		lines := itemsFieldLines(indent, d.step, field, items)
		item := seqItemLines(indent, d.step, SeqItem{KeyField: keyField, Key: keyValue})
		return d.openChild(op, e, append(item, lines...))
	}
	seq := e.value
	if seq.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, here, ReasonFlowCollection)
	}
	if seq.Kind != yaml.SequenceNode {
		return nil, refuse(op, here, ReasonNotASequence)
	}
	for _, it := range seq.Content {
		if it.Kind != yaml.MappingNode {
			return nil, refuse(op, here, ReasonNotAMapping)
		}
	}
	indent, err := d.itemIndent(seq)
	if err != nil {
		return nil, err
	}
	if mergeKey(cur) {
		return nil, refuse(op, here, ReasonMergeKey)
	}
	item := keyedItem(seq, keyField, keyValue)
	if item == nil {
		off, err := d.blockEnd(op, seq)
		if err != nil {
			return nil, err
		}
		lines := append(seqItemLines(indent, d.step, SeqItem{KeyField: keyField, Key: keyValue}),
			itemsFieldLines(indent+2, d.step, field, items)...)
		return splice(d.src, off, off, []byte(d.eol+strings.Join(lines, d.eol))), nil
	}
	if item.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, here, ReasonFlowCollection)
	}
	at := pathString(append(append([]string{}, path...), field))
	fe, err := d.find(op, item, field, at)
	if err != nil {
		return nil, err
	}
	fieldIndent := d.entryIndent(item)
	if fe == nil {
		off, err := d.blockEnd(op, item)
		if err != nil {
			return nil, err
		}
		return splice(d.src, off, off, []byte(d.eol+strings.Join(itemsFieldLines(fieldIndent, d.step, field, items), d.eol))), nil
	}
	if err := d.anchorFree(op, fe, at); err != nil {
		return nil, err
	}
	if fe.value.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, at, ReasonFlowCollection)
	}
	list := fe.value
	empty, err := d.emptyValue(list)
	if err != nil {
		return nil, withOp(err, op)
	}
	if empty {
		return d.openChild(op, fe, seqItemValueLines(fieldIndent, d.step, items))
	}
	if list.Kind == yaml.SequenceNode {
		end, err := d.nodeEnd(op, list)
		if err != nil {
			return nil, err
		}
		first, err := d.offset(list.Content[0])
		if err != nil {
			return nil, withOp(err, op)
		}
		start := d.lines.start(d.lines.lineOf(first))
		return splice(d.src, start, end, []byte(strings.Join(seqItemValueLines(fieldIndent, d.step, items), d.eol))), nil
	}
	if list.Kind == yaml.MappingNode {
		return nil, refuse(op, at, ReasonReplacesCollection)
	}
	start, end, err := d.entrySpan(op, fe)
	if err != nil {
		return nil, err
	}
	repl := []byte(strings.Join(itemsFieldLines(fieldIndent, d.step, field, items), d.eol))
	if end > 0 && d.src[end-1] == '\n' {
		repl = append(repl, d.eol...)
	}
	return splice(d.src, start, end, repl), nil
}

// upsertMapField applies one mapping-valued field of an upsert, in the same
// three places upsertListField's list can land: the key the sequence hangs from
// written from nothing, the item written with the field, and the field replaced
// on the item that already carries it. It is a third walker rather than a
// renderer argument to one of the other two for the same reason they are two:
// what differs is only the lines written, and every refusal, span and comment
// the entries keep is the same code path in all of them.
func upsertMapField(op string, src []byte, path []string, keyField, keyValue, field string, keys map[string]string) ([]byte, error) {
	d, err := open(op, src)
	if err != nil {
		return src, err
	}
	leaf := mapItemLeaf(keyField, keyValue, field, keys)
	if d.root == nil {
		return d.openRoot(chain(path, 0, d.step, leaf)), nil
	}
	cur := d.root
	for i := 0; i < len(path)-1; i++ {
		out, next, done, err := d.descend(op, cur, path, i, leaf)
		if err != nil {
			return nil, err
		}
		if done {
			return out, nil
		}
		cur = next
	}
	last := path[len(path)-1]
	here := pathString(path)
	if err := d.expectMapping(op, cur, here); err != nil {
		return nil, err
	}
	e, err := d.find(op, cur, last, here)
	if err != nil {
		return nil, err
	}
	if e == nil {
		if mergeKey(cur) {
			return nil, refuse(op, here, ReasonMergeKey)
		}
		return d.appendBlock(op, cur, chain(path[len(path)-1:], d.entryIndent(cur), d.step, leaf))
	}
	if err := d.anchorFree(op, e, here); err != nil {
		return nil, err
	}
	if empty, err := d.emptyValue(e.value); err != nil {
		return nil, withOp(err, op)
	} else if empty {
		indent := d.entryIndent(cur) + d.step
		return d.openChild(op, e, mapItemLines(indent, d.step, keyField, keyValue, field, keys))
	}
	seq := e.value
	if seq.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, here, ReasonFlowCollection)
	}
	if seq.Kind != yaml.SequenceNode {
		return nil, refuse(op, here, ReasonNotASequence)
	}
	for _, it := range seq.Content {
		if it.Kind != yaml.MappingNode {
			return nil, refuse(op, here, ReasonNotAMapping)
		}
	}
	indent, err := d.itemIndent(seq)
	if err != nil {
		return nil, err
	}
	if mergeKey(cur) {
		return nil, refuse(op, here, ReasonMergeKey)
	}
	item := keyedItem(seq, keyField, keyValue)
	if item == nil {
		off, err := d.blockEnd(op, seq)
		if err != nil {
			return nil, err
		}
		return splice(d.src, off, off, []byte(d.eol+
			strings.Join(mapItemLines(indent, d.step, keyField, keyValue, field, keys), d.eol))), nil
	}
	if item.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, here, ReasonFlowCollection)
	}
	at := pathString(append(append([]string{}, path...), field))
	fe, err := d.find(op, item, field, at)
	if err != nil {
		return nil, err
	}
	fieldIndent := d.entryIndent(item)
	if fe == nil {
		off, err := d.blockEnd(op, item)
		if err != nil {
			return nil, err
		}
		return splice(d.src, off, off, []byte(d.eol+strings.Join(mapLines(fieldIndent, d.step, field, keys), d.eol))), nil
	}
	if err := d.anchorFree(op, fe, at); err != nil {
		return nil, err
	}
	if fe.value.Style&yaml.FlowStyle != 0 {
		return nil, refuse(op, at, ReasonFlowCollection)
	}
	mapping := fe.value
	empty, err := d.emptyValue(mapping)
	if err != nil {
		return nil, withOp(err, op)
	}
	if empty {
		return d.openChild(op, fe, mapValueLines(fieldIndent, d.step, keys))
	}
	if mapping.Kind == yaml.MappingNode && len(mapping.Content) > 0 {
		// The mapping's own lines are replaced and no more: the field's key line
		// stays as the document wrote it, its comment with it, and so does the
		// comment block above it. The replacement starts where the first key's
		// line does and ends where the last one's written text does, so a trailing
		// comment on that line stays where it was.
		end, err := d.nodeEnd(op, mapping)
		if err != nil {
			return nil, err
		}
		first, err := d.offset(mapping.Content[0])
		if err != nil {
			return nil, withOp(err, op)
		}
		start := d.lines.start(d.lines.lineOf(first))
		return splice(d.src, start, end, []byte(strings.Join(mapValueLines(fieldIndent, d.step, keys), d.eol))), nil
	}
	// A field written with no mapping yet — a scalar or a list the caller is
	// retyping — has nothing to keep: the whole entry goes, its own comment block
	// with it, because the entry is what the mapping takes the place of. A
	// sequence is refused rather than dropped, the same shape and the same reason
	// the scalar writer refuses a mapping (ReasonReplacesCollection).
	if mapping.Kind == yaml.SequenceNode {
		return nil, refuse(op, at, ReasonReplacesCollection)
	}
	start, end, err := d.entrySpan(op, fe)
	if err != nil {
		return nil, err
	}
	repl := []byte(strings.Join(mapLines(fieldIndent, d.step, field, keys), d.eol))
	if end > 0 && d.src[end-1] == '\n' {
		repl = append(repl, d.eol...)
	}
	return splice(d.src, start, end, repl), nil
}

// walk finds the entry for the last element of path, without creating anything.
// It returns the chain of entries from the root, which a removal needs to know
// what it leaves behind, and false when the path is not written in full.
func (d *doc) walk(op string, path []string) ([]step, bool, error) {
	if d.root == nil {
		return nil, false, nil
	}
	var chain []step
	cur := d.root
	for i, key := range path {
		here := pathString(path[:i+1])
		check := d.expectMapping
		if i == len(path)-1 {
			// The mapping an edit names its key in may be a flow mapping: the
			// splice goes inside it, not through it.
			check = d.mappingHolding
		}
		if err := check(op, cur, here); err != nil {
			return nil, false, err
		}
		e, err := d.find(op, cur, key, here)
		if err != nil {
			return nil, false, err
		}
		if e == nil {
			return nil, false, nil
		}
		chain = append(chain, step{parent: cur, e: e})
		if i == len(path)-1 {
			return chain, true, nil
		}
		if e.value.Kind == yaml.AliasNode {
			return nil, false, refuse(op, here, ReasonAnchorOrAlias)
		}
		empty, err := d.emptyValue(e.value)
		if err != nil {
			return nil, false, withOp(err, op)
		}
		if empty {
			return nil, false, nil
		}
		cur = e.value
	}
	return nil, false, nil
}

// step is one element of a path that is written in the document.
type step struct {
	parent *yaml.Node
	e      *entry
}

// appendBlock opens a new line after a block mapping's or sequence's last entry
// and writes the block there, in the document's own line endings.
func (d *doc) appendBlock(op string, m *yaml.Node, lines []string) ([]byte, error) {
	off, err := d.blockEnd(op, m)
	if err != nil {
		return nil, err
	}
	return splice(d.src, off, off, []byte(d.eol+strings.Join(lines, d.eol))), nil
}

// openChild opens a block under a key that is written with no value, on the
// line below it.
func (d *doc) openChild(op string, e *entry, lines []string) ([]byte, error) {
	off, err := d.offset(e.key)
	if err != nil {
		return nil, withOp(err, op)
	}
	off = d.lines.contentEnd(d.lines.lineOf(off))
	return splice(d.src, off, off, []byte(d.eol+strings.Join(lines, d.eol))), nil
}

// openRoot writes a whole document where there is none yet: an empty file, or
// one that holds nothing but comments, which are kept above the new block. The
// new text goes onto a copy of the document, as every other edit's does: an
// append to the caller's own slice would reach into the array behind it, past
// the length the caller lent this package, and hand back bytes that change
// under a caller that goes on writing into its buffer.
func (d *doc) openRoot(lines []string) []byte {
	text := strings.Join(lines, d.eol) + d.eol
	out := append([]byte{}, d.src...)
	if len(out) > 0 && !d.lines.endsWithBreak() {
		out = append(out, []byte(d.eol)...)
	}
	return append(out, []byte(text)...)
}

// verified re-parses an edit's result and refuses it when it does not carry the
// change that was asked for. Nothing leaves this package that has not been read
// back.
func verified(op string, path []string, out []byte, want func(root *yaml.Node) bool) error {
	var n yaml.Node
	if err := yaml.Unmarshal(out, &n); err != nil {
		return refuse(op, pathString(path), ReasonVerification)
	}
	if !want(&n) {
		return refuse(op, pathString(path), ReasonVerification)
	}
	return nil
}

func checkPath(op string, path []string) error {
	if len(path) == 0 {
		return refuse(op, "", ReasonEmptyPath)
	}
	return nil
}

func refuse(op, path string, reason Reason) error {
	return &Error{Op: op, Path: path, Reason: reason}
}

func withOp(err error, op string) error {
	var e *Error
	if errors.As(err, &e) && e.Op == "" {
		e.Op = op
	}
	return err
}

func pathString(path []string) string { return strings.Join(path, ".") }
