package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"
)

// TestDocsProjectImageCatalogDesign: docs/project-image-catalog/ must carry the
// owner's catalog spec verbatim, the reconciliation of that spec against the
// code, and the plan built on the two.
//
// The assertions are two lists per file, and the difference between them is the
// point.
//
// The first is made of sentences the documents state, each naming the control
// that carries a fact — the owner's own words in spec.md, each finding's
// Exists/Missing/Conflicts verdict, each decision's recommended answer, the
// tag-cover algorithm's three tie-breaks, the two exact refusal messages, the
// nightly trigger, the plan's red steps and its named tests. Emptying the
// control that carries one of them fails its own assertion, rather than passing
// on a heading that is still there.
//
// The second is structural anchors — headings, the file table's rows, the task
// labels and the pinned test names — and they are checked so each document keeps
// the shape its sibling folders' documents have. A mutation of a behaviour does
// not, and cannot be made to, fail on an anchor.
//
// The folder is a design: nothing in it is code, and this test pins the
// documents rather than any behaviour. It also pins the one relationship note
// the brief requires in docs/forge-authorship-images/shared-images.md, because
// this folder's README claims that note exists and a claim about another file is
// worth holding to the file.

// projectImageCatalogMustContain fails the test for each want absent from the
// document, so a mutation of any single control is one failing assertion rather
// than one indistinguishable failure. part names which list the string came
// from, so a failure says whether a fact or the document's structure went
// missing.
func projectImageCatalogMustContain(t *testing.T, got, path, part string, want []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("the design's %s is missing %q (%s)", part, w, path)
		}
	}
}
