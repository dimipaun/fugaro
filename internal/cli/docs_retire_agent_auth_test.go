package cli

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestDocsExamplesResolveOnTheDefaultBranch is F1 of
// docs/retire-agent-auth/reconciliation.md. A repository has no auth setting since
// release 2 of docs/model-credentials-routing (X2), so a file that writes
// `auth` is refused on the default branch. The README's two example
// files, the sandbox's own fugaro.yaml and the template `fugaro config example`
// prints still taught the key: a reader who copied one met the refusal, and the
// sample repository the live checks run against could not bootstrap at all.
// RA1 stops all four, so no example a person starts from offers a key no release
// honours.
//
// What this pins, on the default branch (config.ResolveDefaultBranch, the mode
// the launch reads a repository's own file with):
//   - every fenced yaml block in README.md writes no retired key, so the example
//     a reader copies is a file the default branch accepts;
//   - README.md's per-repository example, deploy/sandbox/fugaro.yaml and
//     internal/config/example.yaml each resolve with no problem.
//
// README's other yaml block — the `agent.models` fragment under "Other models
// through OpenRouter" — is a fragment, not a file: it names the lifted keys
// `agent.models.*` (S1, D3237) and cannot resolve on the default branch by
// itself, which is why the retired-key scan above is what judges it.
//
// Mutation (run, restored): write `the oauth value` back into README.md's
// per-repository example, `agent: { the oauth value, ... }` back into
// deploy/sandbox/fugaro.yaml, or `auth: api-key` back into the OpenRouter
// fragment — each fails, naming the key it offers.
func TestDocsExamplesResolveOnTheDefaultBranch(t *testing.T) {
	const readme = "README.md"
	doc := readDoc(t, readme)

	// 1. No example block in README.md writes a retired key.
	for i, block := range fencedYAML(t, readme) {
		if notes := config.RetiredKeyNotes([]byte(block), config.InRepo); len(notes) > 0 {
			t.Errorf("%s's yaml block %d writes the retired key %s: a reader who copies the example meets the default branch's refusal", readme, i+1, notes[0].Path)
		}
	}

	// 2. Each fugaro.yaml a document hands a reader resolves on the default
	// branch. The README's example is read out of its own section rather than
	// picked off the block list, so the block this resolves is the one the
	// section presents as the file a repository starts from.
	example := fencedBlocks(docSection(t, readme, doc, "## Per-repository configuration"))
	if len(example) == 0 {
		t.Fatalf("%s's per-repository section carries no fenced block: this scan is looking at the wrong document", readme)
	}
	for _, tc := range []struct{ what, doc string }{
		{readme + " per-repository example", example[0]},
		{"deploy/sandbox/fugaro.yaml", readDoc(t, "deploy/sandbox/fugaro.yaml")},
		{"internal/config/example.yaml", readDoc(t, "internal/config/example.yaml")},
	} {
		if _, _, ps := config.ResolveDefaultBranch([]byte(tc.doc), nil); len(ps) > 0 {
			t.Errorf("%s resolves with %d problem(s) on the default branch: a reader who copies it is refused; first: %s %s", tc.what, len(ps), ps[0].Path, ps[0].Message)
		}
	}
}
