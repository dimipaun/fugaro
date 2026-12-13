package yamledit_test

import (
	"bytes"
	"testing"

	"github.com/dimipaun/fugaro/internal/yamledit"
)

// TestSetSequenceReplacesScalar pins the write a workflow command needs: a
// scalar — a `build: make` written as one line — becomes a block sequence, the
// items on the lines below the key, and a path the document does not carry yet
// is written the way SetScalar writes it.
func TestSetSequenceReplacesScalar(t *testing.T) {
	const doc = "project: workspace-a\nbuild: make\n"
	got, err := yamledit.SetSequence([]byte(doc), []string{"build"}, []string{"make", "make test"})
	if err != nil {
		t.Fatalf("SetSequence: %v", err)
	}
	const want = "project: workspace-a\nbuild:\n  - make\n  - make test\n"
	if string(got) != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	reparses(t, got)

	// A key written with no value takes the items under it, the way a list
	// written from a bare key does.
	const bare = "build:   # the whole build\n"
	got, err = yamledit.SetSequence([]byte(bare), []string{"build"}, []string{"make"})
	if err != nil {
		t.Fatalf("SetSequence (a bare key): %v", err)
	}
	const bareWant = "build:   # the whole build\n  - make\n"
	if string(got) != bareWant {
		t.Fatalf("got %q, want %q", got, bareWant)
	}
	reparses(t, got)

	// A path the document does not carry is created: nested mappings ending in
	// the key, with the items under it.
	got, err = yamledit.SetSequence([]byte("project: workspace-a\n"),
		[]string{"workflows", "default", "commands", "build"}, []string{"make"})
	if err != nil {
		t.Fatalf("SetSequence (a new path): %v", err)
	}
	const newWant = "project: workspace-a\n" +
		"workflows:\n" +
		"  default:\n" +
		"    commands:\n" +
		"      build:\n" +
		"        - make\n"
	if string(got) != newWant {
		t.Fatalf("got %q, want %q", got, newWant)
	}
	reparses(t, got)
}

// TestSetSequenceKeepsOrderAndRepeats is what tells this write from AddListItem:
// the items are written in the order the caller gave them, and a value the list
// holds twice is written twice rather than collapsed to one.
func TestSetSequenceKeepsOrderAndRepeats(t *testing.T) {
	const doc = "test:\n  - go test ./...\n  - go vet ./...\n"
	items := []string{"make lint", "go test ./...", "make lint"}
	got, err := yamledit.SetSequence([]byte(doc), []string{"test"}, items)
	if err != nil {
		t.Fatalf("SetSequence: %v", err)
	}
	const want = "test:\n  - make lint\n  - go test ./...\n  - make lint\n"
	if string(got) != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	reparses(t, got)

	// Writing the same list twice changes nothing, byte for byte.
	again, err := yamledit.SetSequence(got, []string{"test"}, items)
	if err != nil {
		t.Fatalf("SetSequence (a repeat): %v", err)
	}
	if !bytes.Equal(again, got) {
		t.Fatalf("a repeat rewrote the document:\n%s", again)
	}
}

// TestSetSequenceKeepsComments is the promise the settings writer rests on: the
// comment block above the key, the comment beside it and every comment elsewhere
// in the file stay where the document wrote them, for a scalar replaced and for a
// sequence replaced alike.
func TestSetSequenceKeepsComments(t *testing.T) {
	const doc = "# The workflow's commands.\n" +
		"workflows:\n" +
		"  default:\n" +
		"    commands:\n" +
		"      # build the binary\n" +
		"      build: make   # the whole build\n" +
		"      test:   # the test pass\n" +
		"        - go test ./...\n" +
		"      # lint after the tests\n" +
		"      lint: golangci-lint run\n" +
		"other: keep\n"

	got, err := yamledit.SetSequence([]byte(doc), []string{"workflows", "default", "commands", "build"},
		[]string{"make", "make install"})
	if err != nil {
		t.Fatalf("SetSequence (a scalar): %v", err)
	}
	got, err = yamledit.SetSequence(got, []string{"workflows", "default", "commands", "test"},
		[]string{"go test ./...", "go vet ./..."})
	if err != nil {
		t.Fatalf("SetSequence (a sequence): %v", err)
	}
	const want = "# The workflow's commands.\n" +
		"workflows:\n" +
		"  default:\n" +
		"    commands:\n" +
		"      # build the binary\n" +
		"      build: # the whole build\n" +
		"        - make\n" +
		"        - make install\n" +
		"      test:   # the test pass\n" +
		"        - go test ./...\n" +
		"        - go vet ./...\n" +
		"      # lint after the tests\n" +
		"      lint: golangci-lint run\n" +
		"other: keep\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	reparses(t, got)
}

// TestSetSequenceReplacesABlockScalarItem pins the shape T10 writes for this
// repository's own build/test: a list whose item is a literal or folded block
// scalar, a multi-line command (R2, D3952). The item's extent is not its node's
// line and column, so the write measures it from the block's own indentation,
// and a list that ends in one is replaced whole.
func TestSetSequenceReplacesABlockScalarItem(t *testing.T) {
	const doc = "# The commands.\n" +
		"workflows:\n" +
		"  default:\n" +
		"    commands:\n" +
		"      test:\n" +
		"        - |\n" +
		"          set -e\n" +
		"          go test ./...\n" +
		"other: keep\n"
	got, err := yamledit.SetSequence([]byte(doc), []string{"workflows", "default", "commands", "test"},
		[]string{"set -e", "go test ./...", "go vet ./..."})
	if err != nil {
		t.Fatalf("SetSequence (a literal block scalar): %v", err)
	}
	const want = "# The commands.\n" +
		"workflows:\n" +
		"  default:\n" +
		"    commands:\n" +
		"      test:\n" +
		"        - set -e\n" +
		"        - go test ./...\n" +
		"        - go vet ./...\n" +
		"other: keep\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	reparses(t, got)

	// A block scalar that is not the only item, and a folded one, end the list
	// the same way, and a comment below the list is not taken for its content.
	const multi = "test:\n" +
		"  - make\n" +
		"  - >\n" +
		"    set -e\n" +
		"    go test ./...\n" +
		"# a note after the list\n" +
		"other: keep\n"
	got, err = yamledit.SetSequence([]byte(multi), []string{"test"}, []string{"make", "go vet ./..."})
	if err != nil {
		t.Fatalf("SetSequence (a folded block scalar): %v", err)
	}
	const multiWant = "test:\n" +
		"  - make\n" +
		"  - go vet ./...\n" +
		"# a note after the list\n" +
		"other: keep\n"
	if string(got) != multiWant {
		t.Fatalf("got:\n%s\nwant:\n%s", got, multiWant)
	}
	reparses(t, got)

	// A comment indented past the dash but under the block's content is a
	// comment, not content: the block is measured from the content's
	// indentation, so the comment stays where the document wrote it.
	const between = "test:\n" +
		"  - |\n" +
		"      set -e\n" +
		"    # a note between the content and the next key\n" +
		"other: keep\n"
	got, err = yamledit.SetSequence([]byte(between), []string{"test"}, []string{"make", "go vet ./..."})
	if err != nil {
		t.Fatalf("SetSequence (a comment over the content's indentation): %v", err)
	}
	const betweenWant = "test:\n" +
		"  - make\n" +
		"  - go vet ./...\n" +
		"    # a note between the content and the next key\n" +
		"other: keep\n"
	if string(got) != betweenWant {
		t.Fatalf("got:\n%s\nwant:\n%s", got, betweenWant)
	}
	reparses(t, got)
}

// TestSetSequenceRefusesWhatItCannotWriteSafely pins the shapes this write has no
// bytes for: a mapping it would empty, a flow collection it would splice a block
// sequence into, an empty list, and the paths that name nothing.
func TestSetSequenceRefusesWhatItCannotWriteSafely(t *testing.T) {
	for _, tc := range []struct {
		name   string
		doc    string
		path   []string
		items  []string
		reason yamledit.Reason
	}{
		{"no path", "a: 1\n", nil, []string{"x"}, yamledit.ReasonEmptyPath},
		{"no items", "a: 1\n", []string{"a"}, nil, yamledit.ReasonEmptyList},
		{"a mapping", "a:\n  x: 1\n", []string{"a"}, []string{"x"}, yamledit.ReasonReplacesCollection},
		{"a flow sequence", "a: [x]\n", []string{"a"}, []string{"x"}, yamledit.ReasonFlowCollection},
		{"a flow mapping holding the key", "a: {b: 1}\n", []string{"a"}, []string{"x"}, yamledit.ReasonFlowCollection},
		{"a path that crosses a scalar", "a: 1\n", []string{"a", "b"}, []string{"x"}, yamledit.ReasonNotAMapping},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := yamledit.SetSequence([]byte(tc.doc), tc.path, tc.items)
			if r := yamledit.ReasonOf(err); r != tc.reason {
				t.Fatalf("reason = %q, want %q (got %q, %v)", r, tc.reason, got, err)
			}
			if !bytes.Equal(got, []byte(tc.doc)) {
				t.Fatalf("a refusal returned changed bytes: %q", got)
			}
		})
	}
}
