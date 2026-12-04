package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
)

// TestUpdateRewritesThePublishedLayer: one `fugaro update` takes the retired
// routing key out of the published project layer and out of this machine's own
// layer file, keeeping every other key of the layer, and a second update
// rewrites neither (X5 of docs/model-credentials-routing; release 1's layer
// still writes it, this release's object may not).
func TestUpdateRewritesThePublishedLayer(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	path := localLayerPath(t)

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update failed: %v\n%s%s", err, out, errOut)
	}
	for _, doc := range []struct {
		name string
		text string
	}{
		{"the published project layer", readFileString(t, filepath.Join(r.runs, filepath.FromSlash(config.LayerKey)))},
		{"the local layer file", readFileString(t, path)},
	} {
		if strings.Contains(doc.text, "auth: api-key") {
			t.Errorf("one update left the retired key in %s:\n%s", doc.name, doc.text)
		}
		// The rest of the layer is nobody's to take out: the role models a
		// priced run reads are still there, and so is the profile.
		for _, kept := range []string{"claude-sonnet-5-5", "profiles:", "svc:"} {
			if !strings.Contains(doc.text, kept) {
				t.Errorf("the update took %s out of %s:\n%s", kept, doc.name, doc.text)
			}
		}
	}

	// A second update finds nothing to rewrite: the object and the file are the
	// same bytes and neither writes the key, so the layer stage publishes
	// nothing and this step rewrites nothing.
	first := readFileString(t, filepath.Join(r.runs, filepath.FromSlash(config.LayerKey)))
	if _, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("the repeat update failed: %v\n%s", err, errOut)
	}
	if got := readFileString(t, filepath.Join(r.runs, filepath.FromSlash(config.LayerKey))); got != first {
		t.Errorf("a repeat update rewrote the project layer:\n%s", lineDiff(first, got))
	}
}

// TestTheFileRemovalIsOfferedAsADiff: a repository whose own file still writes
// a retired routing key gets one line from `update` naming the file, and the
// removal itself as a diff — and nothing writes the repository's file, because
// the edit is its owner's to commit or not (X5; U6a's rule for a working tree).
func TestTheFileRemovalIsOfferedAsADiff(t *testing.T) {
	root := repoCheckout(t, githubOrigin, refreshYAML)
	t.Chdir(root)
	e, out := checkoutEngine(t, nil)

	e.rewriteLayerRouting(theUpdateLeavesTheRemoval(t.Context()))

	seen := out.String()
	if !strings.Contains(seen, "  - agent: { auth: oauth }") {
		t.Fatalf("the run printed no diff of the removal for the file that writes it:\n%s", seen)
	}
	if !strings.Contains(seen, repoNoticeYAMLFile+": "+layerRoutingEdit) {
		t.Errorf("the offer does not name the file and the edit:\n%s", seen)
	}
	if !strings.Contains(seen, "acme/app: "+string(initflow.RepoNeedsYou)+": ") {
		t.Errorf("the offer does not name the repository and its state:\n%s", seen)
	}
	if got := convergeRead(t, filepath.Join(root, repoNoticeYAMLFile)); got != refreshYAML {
		t.Errorf("%s after the step:\n%s\nwant it left exactly as the repository committed it", repoNoticeYAMLFile, got)
	}
}

// TestTheOfferedRemovalDiffIsBounded: a repository's own file is input this run
// does not control (gitprov.MaxContentsBytes), and the offer's diff may not
// build lineDiff's quadratic table over one: a file with the retired key beside
// enough lines that the table would be enormous gets the skip note instead of
// the diff, so the update cannot be OOMed by a checkout (X5).
func TestTheOfferedRemovalDiffIsBounded(t *testing.T) {
	root := repoCheckout(t, githubOrigin, refreshYAML+strings.Repeat("# filler\n", 4000))
	t.Chdir(root)
	e, out := checkoutEngine(t, nil)

	e.rewriteLayerRouting(theUpdateLeavesTheRemoval(t.Context()))

	seen := out.String()
	if !strings.Contains(seen, "the diff is skipped") {
		t.Fatalf("the offer built the full diff for a file whose table would be enormous:\n%s", seen)
	}
	if strings.Contains(seen, "  - agent: { auth: oauth }") {
		t.Errorf("the offer printed the diff it meant to skip:\n%s", seen)
	}
}
