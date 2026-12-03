package cli

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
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

// TestUpdateFansTheStrippedLayerOutToTheRepositoryCopies: the object this step
// rewrites is the one every repository of the project resolves against, and the
// per-repository copies under builds/ are read by the daily image check. The
// layer stage and `fugaro config publish` both fan a publish out to them, so a
// rewrite that did not would leave each copy writing the retired key and
// doctor's project-layer-copy check reporting it until a build rewrote one
// (X5).
func TestUpdateFansTheStrippedLayerOutToTheRepositoryCopies(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)

	if _, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("fugaro update failed: %v\n%s", err, errOut)
	}
	copies, err := filepath.Glob(filepath.Join(r.runs, "builds", "*", "project-layer.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(copies) == 0 {
		t.Fatalf("the update wrote no repository copy of the layer under %s", r.runs)
	}
	for _, p := range copies {
		got := readFileString(t, p)
		if strings.Contains(got, "auth: api-key") {
			t.Errorf("the copy %s still writes the retired key:\n%s", p, got)
		}
		if !strings.Contains(got, "claude-sonnet-5-5") {
			t.Errorf("the copy %s lost the rest of the layer:\n%s", p, got)
		}
	}
}

// TestARefusedLayerFanOutWarnsAndDoesNotFailTheUpdate: the fan-out this step
// added is the one thing in it that reaches every repository of the project, so
// a copy a concurrent publisher already wrote must be a warning naming the
// state, never the update's failure — the keys ARE out of the object, which is
// what the step is for (the HARD RULE; fanOutLayer's errNewerLayerCopy, X5).
func TestARefusedLayerFanOutWarnsAndDoesNotFailTheUpdate(t *testing.T) {
	r := newLayerRig(t, testProjectLayer)
	fakeTerminal(t)
	old := layerCopyWriteRace
	t.Cleanup(func() { layerCopyWriteRace = old })
	var once sync.Once
	layerCopyWriteRace = func(ctx context.Context, b *blobx.Bucket, key string) {
		// A faster publisher's copy lands between writeLayerCopy's read and its
		// conditional write, which is what writeLayerCopy refuses.
		once.Do(func() { _ = b.Put(ctx, key, []byte(minimalAnchored), "application/yaml") })
	}

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("a refused fan-out failed the update: %v\n%s%s", err, out, errOut)
	}
	if got := out + errOut; !strings.Contains(got, "repository copy(ies) did not land") {
		t.Errorf("the update does not warn that a copy did not land:\n%s", got)
	}
	if got := readFileString(t, filepath.Join(r.runs, filepath.FromSlash(config.LayerKey))); strings.Contains(got, "auth: api-key") {
		t.Errorf("the object still writes the retired key:\n%s", got)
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

// TestUpdateOffersTheRemovalButNeverRewritesTheLayerInAnAgentsSession: the
// retired routing keys are a cloud write this step may not make in a coding
// agent's session (the layer stage's own rule for the object), so a run there
// names the key it would have taken out, with the command to run, and leaves
// the object as it is. A layer with nothing to rewrite earns no line: the
// step's own read is what decides, and a session is not told to run a command
// for a key there is none of (X5).
//
// The offer is not gated by the session — it writes nothing — and these tests
// read the enrolled files through TestMain's seam, which the marker does not
// gate, so its diff prints here; in a real session the enrolled read is refused
// and there is no file to offer.
func TestUpdateOffersTheRemovalButNeverRewritesTheLayerInAnAgentsSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		// layer is the published object this run finds.
		layer string
		// wantWarn is whether the session names the key it left behind.
		wantWarn bool
	}{
		{"a layer still writing the key", testProjectLayer, true},
		{"a layer with nothing to rewrite", layerAfterUpdate(t, testProjectLayer), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := repoCheckout(t, githubOrigin, refreshYAML)
			t.Chdir(root)
			e, out := checkoutEngine(t, nil)
			noAgentSession(t)
			t.Setenv(agentMarkers[0], "1")
			read := layerPublishedRead
			t.Cleanup(func() { layerPublishedRead = read })
			layerPublishedRead = func(context.Context, *localcfg.Config, string) ([]byte, int64, bool, error) {
				return []byte(tc.layer), 1, true, nil
			}

			e.rewriteLayerRouting(theUpdateLeavesTheRemoval(t.Context()))

			seen := out.String()
			// The offer is not gated by the session (it writes nothing);
			// TestMain's enrolled-read seam is what lets it show a file
			// here.
			if !strings.Contains(seen, "  - agent: { auth: oauth }") {
				t.Fatalf("the session printed no diff of the file removal:\n%s", seen)
			}
			// The session's own sentence, not merely "still writes the key":
			// the write warning carries that fragment too, so a test that took
			// either would pass with the session's guard gone and pin nothing
			// (X5, D3352).
			if got := strings.Contains(seen, "a coding agent's session makes no cloud writes"); got != tc.wantWarn {
				t.Errorf("the session said its own line=%v, want %v:\n%s", got, tc.wantWarn, seen)
			}
			if got := strings.Contains(seen, "still writes defaults.agent.auth"); got != tc.wantWarn {
				t.Errorf("the session warned=%v, want %v:\n%s", got, tc.wantWarn, seen)
			}
			if strings.Contains(seen, "rewrote "+config.LayerKey) {
				t.Errorf("the session rewrote the project layer:\n%s", seen)
			}
		})
	}
}
