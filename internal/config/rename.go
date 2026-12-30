package config

import (
	"maps"
	"slices"
	"sync/atomic"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/yamledit"
)

// readOldNames counts the commands that have it on: two may overlap and end in
// either order.
var readOldNames atomic.Int32

// ReadOldNames makes this process's reads of the project config and the repo
// settings take a key's old name, until the function it returns is called. Only
// the commands that move an installation past the rename turn it on, `config
// pull` and `budget kill`; for every other one an old name is refused.
func ReadOldNames() (done func()) {
	readOldNames.Add(1)
	return func() { readOldNames.Add(-1) }
}

// ReadsOldNames is whether ReadOldNames is on.
func ReadsOldNames() bool { return readOldNames.Load() > 0 }

// OldNameError is a document whose old key cannot be renamed for its author.
type OldNameError struct {
	Old, New string
	// Both says the document writes the two names.
	Both bool
}

func (e *OldNameError) Error() string {
	if e.Both {
		return e.Old + " and " + e.New + " are both set: keep one"
	}
	return "rename " + e.Old + " to " + e.New + " by hand"
}

// RenameTopLevel is data with its top-level key old renamed to now, or data
// itself where there is none. On an error, an *OldNameError, it is data too. A
// document that does not parse is left for its reader to refuse.
func RenameTopLevel(data []byte, old, now string) ([]byte, error) {
	if !hasTopLevel(data, old) {
		return data, nil
	}
	out, err := yamledit.RenameKey(data, old, now)
	if err != nil {
		return data, &OldNameError{Old: old, New: now, Both: yamledit.ReasonOf(err) == yamledit.ReasonBothKeys}
	}
	// One a merge key brings in is not written where it could be renamed.
	if hasTopLevel(out, old) {
		return data, &OldNameError{Old: old, New: now, Both: hasTopLevel(data, now)}
	}
	return out, nil
}

func hasTopLevel(data []byte, key string) bool {
	var top map[string]yaml.Node
	if yamledit.SafeDecode(func() error { return yaml.Unmarshal(data, &top) }) != nil {
		return false
	}
	_, ok := top[key]
	return ok
}

// RenameReposKeys is a repo settings document with the old names of its keys
// renamed: every one of them, or on an error none.
func RenameReposKeys(data []byte) ([]byte, error) {
	out := data
	for _, old := range slices.Sorted(maps.Keys(renamedLayerKeys)) {
		var err error
		if out, err = RenameTopLevel(out, old, renamedLayerKeys[old]); err != nil {
			return data, err
		}
	}
	return out, nil
}
