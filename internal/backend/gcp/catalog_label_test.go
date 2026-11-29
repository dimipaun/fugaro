package gcp

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"testing"

	cloudbuild "google.golang.org/api/cloudbuild/v1"

	"github.com/dimipaun/fugaro/images"
)

// TestCatalogLabelsInputs: a catalog build writes the hash of what it built
// from on the image it pushes, as the label D3469 asks for. The hash is the
// sha256 of the three inputs the entry's record states — the definition's
// sha256, the context's sha256 and the base-image epoch — so the label a
// person reads in the registry names the build the record names, and any one
// of the three moving moves it.
func TestCatalogLabelsInputs(t *testing.T) {
	s := catalogBuildSpec(t)
	b := catalogRequest(t, s)
	hash := catalogInputsHash(s)
	if len(hash) != 64 {
		t.Fatalf("the inputs hash %q is not 64 hex digits", hash)
	}
	script := strings.Join(step(t, b, "build").Args, "\n")
	labelLine := `--label "` + catalogInputsLabel + `=` + hash + `" \`
	if !strings.Contains(script, labelLine) {
		t.Fatalf("the build step does not write %s: %q", labelLine, script)
	}
	if n := strings.Count(script, `--label "`+catalogInputsLabel+`=`); n != 1 {
		t.Fatalf("the build step writes the inputs label %d times, want one: %q", n, script)
	}
	// Beside the template's own labels and with the line's own indentation, so
	// the step's docker build keeps one continuation chain: the label stands
	// directly after the base digest the template writes.
	lines := strings.Split(script, "\n")
	for i, line := range lines {
		if !strings.Contains(line, catalogInputsLabel+"=") {
			continue
		}
		if i == 0 || strings.TrimSpace(lines[i-1]) != catalogLabelAnchor {
			t.Fatalf("the inputs label is not written beside the template's own labels: %q", script)
		}
		if lead := line[:len(line)-len(strings.TrimLeft(line, " \t"))]; lead == "" {
			t.Fatalf("the inputs label line carries no indentation: %q", line)
		}
	}
	// The label is on the candidate, and the promote step tags latest with the
	// digest that candidate pushed: nothing between the two copies the image
	// into one without the label.
	if promote := strings.Join(step(t, b, "promote").Args, "\n"); !strings.Contains(promote, "image-digest") || !strings.Contains(promote, "$$IMAGE:latest") {
		t.Fatalf("the promote step does not tag the pushed candidate latest: %q", promote)
	}

	// Each of the three inputs moves the hash: a spec that built from another
	// definition, another context or another epoch carries another label.
	for _, tc := range []struct {
		name string
		move func(*CatalogBuildSpec)
	}{
		{"definition", func(s *CatalogBuildSpec) { s.Definition.SHA256 = strings.Repeat("d", 64) }},
		{"context", func(s *CatalogBuildSpec) {
			s.Context, s.ContextCommit, s.ContextSHA256 = ".", s.Definition.SourceCommit, strings.Repeat("e", 64)
		}},
		{"epoch", func(s *CatalogBuildSpec) { s.Epoch++ }},
	} {
		moved := s
		tc.move(&moved)
		if got := catalogInputsHash(moved); got == hash {
			t.Fatalf("the inputs hash did not move with the %s", tc.name)
		}
		movedScript := strings.Join(step(t, catalogRequest(t, moved), "build").Args, "\n")
		if want := `--label "` + catalogInputsLabel + `=` + catalogInputsHash(moved) + `" \`; !strings.Contains(movedScript, want) {
			t.Fatalf("a build whose %s moved does not carry %s: %q", tc.name, want, movedScript)
		}
	}
}

// TestLabelLeavesSaltAlone: the label is written by the request and by nothing
// the template holds, which is what keeps an installation that starts writing
// it from rebuilding every entry for it. Were the label in
// images/derived/cloudbuild.yaml, the template salt — the sha256 of that file
// and the release — would move for every installation at once and the nightly
// check would rebuild every entry: it is not in the template, it travels as no
// substitution, and the salt is still that file and the release alone.
func TestLabelLeavesSaltAlone(t *testing.T) {
	if strings.Contains(string(images.CloudBuild), catalogInputsLabel) {
		t.Fatalf("the embedded template names %s: the template salt moves for it", catalogInputsLabel)
	}
	s := catalogBuildSpec(t)
	b := catalogRequest(t, s)
	hash := catalogInputsHash(s)
	for name, value := range b.Substitutions {
		if strings.Contains(value, hash) || strings.Contains(name, "INPUT") {
			t.Fatalf("the inputs label travelled as the substitution %s", name)
		}
	}
	// The epoch still reaches the record as the spec stated it: the label is
	// written from that field and does not take its place.
	if env := step(t, b, catalogRecordStepID).Env; !slices.Contains(env, "EPOCH="+strconv.Itoa(s.Epoch)) {
		t.Fatalf("the record step's env %v does not carry the epoch %d", env, s.Epoch)
	}
	sum := sha256.Sum256(append(append([]byte{}, images.CloudBuild...), []byte("\x00"+"1.2.3")...))
	if got := TemplateSalt("1.2.3"); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("TemplateSalt = %q, want the embedded template and the release alone", got)
	}
}

// catalogRequest renders s and fails the test when the request is refused.
func catalogRequest(t *testing.T, s CatalogBuildSpec) *cloudbuild.Build {
	t.Helper()
	b, err := CatalogBuildRequest("proj-1234", s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
