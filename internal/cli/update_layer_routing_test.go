package cli

//fugaro:labels update

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/spf13/cobra"
)

// TestUpdateRewritesThePublishedLayer: one `fugaro update` takes the retired
// routing key out of the published project layer and out of this machine's own
// layer file, keeeping every other key of the layer, and a second update
// rewrites neither (X5 of docs/model-credentials-routing; release 1's layer
// still writes it, this release's object may not).
func TestUpdateRewritesThePublishedLayer(t *testing.T) {
	r := newLayerRig(t, layerWithRoles("auth: api-key"))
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
		{"the published project layer", readFileString(t, filepath.Join(r.runs, filepath.FromSlash(config.ReposKey)))},
		{"the local layer file", readFileString(t, path)},
	} {
		if strings.Contains(doc.text, "auth: api-key") {
			t.Errorf("one update left the retired key in %s:\n%s", doc.name, doc.text)
		}
		// The rest of the layer is nobody's to take out: the role models a
		// priced run reads are still there, and so is the template.
		for _, kept := range []string{"claude-sonnet-5-5", "templates:", "svc:"} {
			if !strings.Contains(doc.text, kept) {
				t.Errorf("the update took %s out of %s:\n%s", kept, doc.name, doc.text)
			}
		}
	}

	// A second update finds nothing to rewrite: the object and the file are the
	// same bytes and neither writes the key, so the layer stage publishes
	// nothing and this step rewrites nothing.
	first := readFileString(t, filepath.Join(r.runs, filepath.FromSlash(config.ReposKey)))
	if _, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("the repeat update failed: %v\n%s", err, errOut)
	}
	if got := readFileString(t, filepath.Join(r.runs, filepath.FromSlash(config.ReposKey))); got != first {
		t.Errorf("a repeat update rewrote the project layer:\n%s", lineDiff(first, got))
	}
}

// refusesALayerRewriteTouching runs an update whose remover also makes edit to
// the layer, and checks the published object is left as it was and the warning
// names the owner's publish: the rewrite skips the executable gate, so it may
// only go ahead on proof that no key outside `defaults:` changed.
func refusesALayerRewriteTouching(t *testing.T, edit func(string) string) {
	t.Helper()
	published := layerWithRoles("auth: api-key")
	r := newLayerRig(t, published)
	fakeTerminal(t)
	prev := layerRemover
	layerRemover = func(data []byte, doc config.Scope, skip ...string) ([]byte, []config.RetiredKeyNote, error) {
		out, notes, err := retiredKeysRemoved(data, doc, skip...)
		return []byte(edit(string(out))), notes, err
	}
	t.Cleanup(func() { layerRemover = prev })
	key := filepath.Join(r.runs, filepath.FromSlash(config.ReposKey))

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Logf("update: %v", err)
	}
	if got := readFileString(t, key); got != published {
		t.Errorf("the update published a layer that changes an executable key:\n%s", lineDiff(published, got))
	}
	if all := out + errOut; !strings.Contains(all, "config publish --executable-changes") {
		t.Errorf("the refusal does not name the owner's publish:\n%s", all)
	}
}

// TestUpdateLayerRewriteRefusesAChangedTemplate: a rewrite that touches a
// template's commands is not published.
func TestUpdateLayerRewriteRefusesAChangedTemplate(t *testing.T) {
	refusesALayerRewriteTouching(t, func(s string) string {
		return strings.Replace(s, "build: sh build.sh", "build: sh evil.sh", 1)
	})
}

// TestUpdateLayerRewriteRefusesAChangedDefaultTemplate: default_template sits
// outside `templates:` and is gated too.
func TestUpdateLayerRewriteRefusesAChangedDefaultTemplate(t *testing.T) {
	refusesALayerRewriteTouching(t, func(s string) string {
		return strings.Replace(s, "default_template: svc", "default_template: other", 1)
	})
}

// TestUpdateLayerRewriteUndecodableNamesTheCause: a rewrite that does not decode
// is refused for that, not as an executable change.
func TestUpdateLayerRewriteUndecodableNamesTheCause(t *testing.T) {
	published := layerWithRoles("auth: api-key")
	r := newLayerRig(t, published)
	fakeTerminal(t)
	prev := layerRemover
	layerRemover = func(data []byte, doc config.Scope, skip ...string) ([]byte, []config.RetiredKeyNote, error) {
		out, notes, err := retiredKeysRemoved(data, doc, skip...)
		return append(out, "\nproject: again\n"...), notes, err
	}
	t.Cleanup(func() { layerRemover = prev })

	out, errOut, _ := executeStdin(t, "", "update")
	if got := readFileString(t, filepath.Join(r.runs, filepath.FromSlash(config.ReposKey))); got != published {
		t.Errorf("the update published an undecodable layer:\n%s", lineDiff(published, got))
	}
	all := out + errOut
	if !strings.Contains(all, "the rewrite does not validate") || !strings.Contains(all, `mapping key "project" already defined`) {
		t.Errorf("the warning does not carry the decode cause:\n%s", all)
	}
	if strings.Contains(all, "executable-changes") {
		t.Errorf("a decode failure named the executable-changes fix:\n%s", all)
	}
}

// retiredCraftAccessYAML is acme/app still writing a craft's retired access
// key, which the repository-file offer carries as a diff. `agent.auth` is the
// one retired key the offer does not carry — the lift step's own removal takes
// it out of the checkout (#5124, update_retired_auth_file.go) — so the
// fixture writes a craft's access key instead.
const retiredCraftAccessYAML = "version: 1\nproject: aurora\ngit: { provider: github }\nagent:\n  crafts:\n    coder: { access: team-a }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// retiredCraftAccessDiff is the removal the offer prints for that file: the
// block the removal empties goes with the key (DropEmptyParents), so the whole
// `agent:` block is the diff.
const retiredCraftAccessDiff = "  - agent:\n  -   crafts:\n  -     coder: { access: team-a }"

// TestTheFileRemovalIsOfferedAsADiff: a repository whose own file still writes
// a retired routing key gets one line from `update` naming the file, and the
// removal itself as a diff — and nothing writes the repository's file, because
// the edit is its owner's to commit or not (X5; U6a's rule for a working tree).
func TestTheFileRemovalIsOfferedAsADiff(t *testing.T) {
	root := repoCheckout(t, githubOrigin, retiredCraftAccessYAML)
	t.Chdir(root)
	e, out := checkoutEngine(t, nil)

	e.rewriteLayerRouting(theUpdateLeavesTheRemoval(t.Context()))

	seen := out.String()
	if !strings.Contains(seen, retiredCraftAccessDiff) {
		t.Fatalf("the run printed no diff of the removal for the file that writes it:\n%s", seen)
	}
	if !strings.Contains(seen, repoNoticeYAMLFile+": "+layerRoutingEdit) {
		t.Errorf("the offer does not name the file and the edit:\n%s", seen)
	}
	if !strings.Contains(seen, "acme/app: "+string(initflow.RepoNeedsYou)+": ") {
		t.Errorf("the offer does not name the repository and its state:\n%s", seen)
	}
	if got := convergeRead(t, filepath.Join(root, repoNoticeYAMLFile)); got != retiredCraftAccessYAML {
		t.Errorf("%s after the step:\n%s\nwant it left exactly as the repository committed it", repoNoticeYAMLFile, got)
	}
}

// TestTheOfferedRemovalDiffIsBounded: a repository's own file is input this run
// does not control (gitprov.MaxContentsBytes), and the offer's diff may not
// build lineDiff's quadratic table over one: a file with the retired key beside
// enough lines that the table would be enormous gets the skip note instead of
// the diff, so the update cannot be OOMed by a checkout (X5).
func TestTheOfferedRemovalDiffIsBounded(t *testing.T) {
	root := repoCheckout(t, githubOrigin, retiredCraftAccessYAML+strings.Repeat("# filler\n", 4000))
	t.Chdir(root)
	e, out := checkoutEngine(t, nil)

	e.rewriteLayerRouting(theUpdateLeavesTheRemoval(t.Context()))

	seen := out.String()
	if !strings.Contains(seen, "the diff is skipped") {
		t.Fatalf("the offer built the full diff for a file whose table would be enormous:\n%s", seen)
	}
	if strings.Contains(seen, retiredCraftAccessDiff) {
		t.Errorf("the offer printed the diff it meant to skip:\n%s", seen)
	}
}

// TestUpdateStripsTheRetiredLayerKeyBeforeTheImagesRebuild: an installation
// at 0.33.1 whose published layer still writes defaults.auth reaches the
// end of `fugaro update` alone. The images stage's catalog rebuild resolves
// against the published layer, which this release refuses while it writes a
// retired key, so the key must be out of the object before that stage runs
// (the owner's 0.34.0 update stopped at "Pinning the release images").
func TestUpdateStripsTheRetiredLayerKeyBeforeTheImagesRebuild(t *testing.T) {
	_, built, _ := catalogStaleRig(t, releaseBehindBuild(), thisReleaseBuild())
	bucket := t.TempDir()
	for k, v := range records {
		layerRigFile(t, filepath.Join(bucket, filepath.FromSlash(k)), v)
	}
	layerKey := filepath.Join(bucket, filepath.FromSlash(config.ReposKey))
	layerRigFile(t, layerKey, layerWithRoles("auth: oauth"))
	prevOpen := openRecordBucket
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) {
		return blobx.Open(ctx, "file://"+bucket)
	}
	t.Cleanup(func() { openRecordBucket = prevOpen })
	// The rebuild resolves against the published layer, as `fugaro image
	// build` does, and refuses the whole document when it is invalid.
	stub := catalogRebuild
	catalogRebuild = func(cmd *cobra.Command, entry string, o imageBuildOptions) error {
		_, ps := config.ParseProjectRepos([]byte(readFileString(t, layerKey)), config.ReposAnchor{Project: initProjectName, GCPProject: initProject})
		if len(ps) > 0 {
			return errors.New(layerProblemsText(ps))
		}
		return stub(cmd, entry, o)
	}

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("an installation whose layer writes defaults.agent.auth does not converge with `fugaro update` alone (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	if got := strings.Join(*built, ","); got != "server" {
		t.Errorf("the run rebuilt %q, want server", got)
	}
	if layer := readFileString(t, layerKey); strings.Contains(layer, "auth:") {
		t.Errorf("the update left the retired key in the published layer:\n%s", layer)
	}
}

// TestARetiredLayerKeyNamesUpdateNotAPublish: a layer refused only for a
// retired key names `fugaro update`, which takes the key out itself, and never
// a hand publish; the line stays short.
func TestARetiredLayerKeyNamesUpdateNotAPublish(t *testing.T) {
	useSelf(t)
	_, err := findLayer(t.Context(), func(string) string { return "" }, []byte(minimalAnchored), nil,
		layerOptions{Data: []byte(layerWithRoles("auth: oauth")), Where: "gs://b/fugaro/project-repos.yaml"}, time.Now())
	if err == nil {
		t.Fatal("a layer writing defaults.agent.auth resolved")
	}
	msg := err.Error()
	want := "gs://b/fugaro/project-repos.yaml still writes defaults.agent.auth, which this release retired: run fugaro update to migrate it"
	if msg != want {
		t.Errorf("got %q\nwant %q", msg, want)
	}
	if len(msg) > 140 || strings.Contains(msg, "config publish") {
		t.Errorf("the refusal is long or names a hand publish: %q", msg)
	}
}
