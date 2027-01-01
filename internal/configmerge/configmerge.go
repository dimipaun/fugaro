// Package configmerge merges two YAML documents against their common base,
// key by key (D4092). It is what a publish does when the bucket moved under
// the working copy: different keys merge and publish, and a key both sides
// changed to different values is a conflict the caller must resolve before
// anything is written.
//
// The merge is structural, over mapping nodes: a list is one value, and only
// a mapping is descended into. The result keeps ours' comments and order,
// because ours is the document a person is looking at. Anchors, aliases,
// merge keys, explicit tags and repeated keys are refused, as the shared
// config's own reader refuses them: an alias or a merge key could carry a
// value past a key check, and a tag could make a key read differently here
// and in the typed parser.
//
// Nothing here reads or writes a bucket: Merge3 takes three byte slices and
// returns the merged document plus its conflicts.
package configmerge

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// Side names one of the two documents a conflict can be resolved to.
type Side string

const (
	// SideOurs resolves a conflict to the working copy's value.
	SideOurs Side = "ours"
	// SideTheirs resolves a conflict to the bucket's value.
	SideTheirs Side = "theirs"
)

func (s Side) valid() bool { return s == SideOurs || s == SideTheirs }

// Resolution says how to settle the conflicts of a merge. Keys, keyed by
// Conflict.Key, win over All; a conflict named by neither stays unresolved
// and Resolve refuses it.
type Resolution struct {
	All  Side
	Keys map[string]Side
}

// Conflict is a key changed on both sides to different values (including a
// delete against an edit). Base, Ours and Theirs are the three values as one
// line each, empty for a side that does not hold the key; a held null or empty
// string is rendered as null or "" so it is not read as an absent key.
type Conflict struct {
	Path               []string
	Base, Ours, Theirs string
}

// Key is the conflict's path in the spelling a --ours=KEY flag uses.
func (c Conflict) Key() string { return keyString(c.Path) }

// ShownKey is Key as it may be printed.
func (c Conflict) ShownKey() string { return shownKey(c.Path) }

// Result is a three-way merge's outcome: the merged document, and the
// conflicts that keep it from being written as is.
type Result struct {
	Merged    []byte
	Conflicts []Conflict

	// The parsed documents, kept so Resolve can take a side's value for a
	// conflicting key without re-reading anything.
	base, ours, theirs *yaml.Node
}

// ChangeKind says how a key differs from the base.
type ChangeKind string

const (
	ChangeAdded   ChangeKind = "added"
	ChangeRemoved ChangeKind = "removed"
	ChangeChanged ChangeKind = "changed"
)

// Change is one key-level difference between a base and a working copy.
// Base and Ours are the two values as one line each, empty for the side that
// does not hold the key; a held null or empty string is rendered as null or
// "" so it is not read as an absent key.
type Change struct {
	Path       []string
	Kind       ChangeKind
	Base, Ours string
	// Gained and Lost are the items of a list only Ours and only Base hold.
	Gained, Lost []string
}

// Key is the change's path, as Conflict.Key spells it.
func (c Change) Key() string { return keyString(c.Path) }

// ShownKey is Key as it may be printed.
func (c Change) ShownKey() string { return shownKey(c.Path) }

// Merge3 merges ours and theirs against base. All three documents are
// required: a nil one is refused, never read as an absent side. A key changed
// on one side takes that side; changed on both sides to the same value it
// merges; to different values it is a Conflict, and the merged document keeps
// ours' value there. The merged bytes are valid YAML either way; a caller with
// a conflict writes neither the bucket nor the working copy.
func Merge3(base, ours, theirs []byte) (Result, error) {
	bd, od, td, err := parse3(base, ours, theirs)
	if err != nil {
		return Result{}, err
	}
	// Merging a document with itself is the identity: return the bytes
	// rather than an encoder's rendering of them.
	if bytes.Equal(base, ours) && bytes.Equal(ours, theirs) {
		return Result{Merged: ours, base: bd, ours: od, theirs: td}, nil
	}
	merged, conflicts, err := mergeRoot(bd, od, td, nil)
	if err != nil {
		return Result{}, err
	}
	out, err := Marshal(merged)
	if err != nil {
		return Result{}, err
	}
	return Result{Merged: out, Conflicts: conflicts, base: bd, ours: od, theirs: td}, nil
}

// Resolve settles r's conflicts as res says and returns the merged document.
// A conflict res names neither by key nor by All is refused, so a partial
// resolution writes nothing.
func Resolve(r Result, res Resolution) ([]byte, error) {
	if r.ours == nil {
		return nil, errors.New("is not a merge result")
	}
	if res.All != "" && !res.All.valid() {
		return nil, fmt.Errorf("names an unknown side %q", res.All)
	}
	for key, side := range res.Keys {
		if !side.valid() {
			return nil, fmt.Errorf("names an unknown side %q for %q", side, key)
		}
	}
	merged, unresolved, err := mergeRoot(r.base, r.ours, r.theirs, &res)
	if err != nil {
		return nil, err
	}
	if len(unresolved) > 0 {
		keys := make([]string, len(unresolved))
		for i, c := range unresolved {
			keys[i] = c.ShownKey()
		}
		return nil, fmt.Errorf("leaves %s unresolved", strings.Join(keys, ", "))
	}
	return Marshal(merged)
}

// Diff lists the key-level changes that turn base into ours, in base's order
// with ours' added keys last. Mappings are descended into; a list is one
// value.
func Diff(base, ours []byte) ([]Change, error) {
	bd, err := parseDoc("base", base)
	if err != nil {
		return nil, err
	}
	od, err := parseDoc("ours", ours)
	if err != nil {
		return nil, err
	}
	var changes []Change
	diffMappings(nil, bd.Content[0], od.Content[0], &changes)
	return changes, nil
}

// parse3 parses and checks the three documents a merge reads. A missing or
// unreadable document is reported by name.
func parse3(base, ours, theirs []byte) (bd, od, td *yaml.Node, err error) {
	if bd, err = parseDoc("base", base); err != nil {
		return nil, nil, nil, err
	}
	if od, err = parseDoc("ours", ours); err != nil {
		return nil, nil, nil, err
	}
	if td, err = parseDoc("theirs", theirs); err != nil {
		return nil, nil, nil, err
	}
	return bd, od, td, nil
}

// parseDoc reads one document and holds it to the shape every writer of
// these documents produces: one document, one mapping, no anchor, alias,
// merge key, explicit tag or repeated key.
func parseDoc(which string, data []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%s is not valid YAML: %s", which, pluginwire.TokenRE.ReplaceAllString(err.Error(), "<credential>"))
	}
	var more yaml.Node
	switch err := dec.Decode(&more); {
	case err == nil:
		return nil, fmt.Errorf("%s holds more than one YAML document", which)
	case !errors.Is(err, io.EOF):
		return nil, fmt.Errorf("%s is not valid YAML: %s", which, pluginwire.TokenRE.ReplaceAllString(err.Error(), "<credential>"))
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s is not a YAML mapping", which)
	}
	if err := checkNode(&doc); err != nil {
		return nil, fmt.Errorf("%s %v", which, err)
	}
	return &doc, nil
}

// checkNode mirrors the shared config reader's refusal (checkSharedNode):
// an alias or a merge key could carry a value past the key checks, and a tag
// could make a key read differently here and in the typed parser.
func checkNode(n *yaml.Node) error {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return fmt.Errorf("uses a YAML anchor or alias (line %d)", n.Line)
	}
	if n.Style&yaml.TaggedStyle != 0 {
		return fmt.Errorf("uses an explicit YAML tag %q (line %d)", pluginwire.Redact(n.Tag), n.Line)
	}
	if n.Kind == yaml.MappingNode {
		seen := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			switch {
			case k.Kind != yaml.ScalarNode:
				return fmt.Errorf("has a key that is not a plain value (line %d)", k.Line)
			case k.Value == "<<" || k.Tag == "!!merge":
				return fmt.Errorf("uses a YAML merge key << (line %d)", k.Line)
			case seen[k.Value]:
				return fmt.Errorf("repeats the key %q (line %d)", pluginwire.Redact(k.Value), k.Line)
			}
			seen[k.Value] = true
		}
	}
	for _, c := range n.Content {
		if err := checkNode(c); err != nil {
			return err
		}
	}
	return nil
}
