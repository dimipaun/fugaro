package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"
)

const enginesOrderSentence = "Order, lowest to highest: the project default, a path rule, the repository's own entry, a rule that names the repository, then `--engine`."

func TestDocsEnginesNamesTheOrder(t *testing.T) {
	multi := flattenDoc(readDoc(t, "docs/multi-model.md"))
	layer := flattenDoc(readDoc(t, "docs/repo-settings.md"))
	for name, doc := range map[string]string{"docs/multi-model.md": multi, "docs/repo-settings.md": layer} {
		if !strings.Contains(doc, enginesOrderSentence) {
			t.Errorf("%s lacks the pinned order sentence %q", name, enginesOrderSentence)
		}
	}
}

func TestDocsEnginesNamesTheCommands(t *testing.T) {
	multi := flattenDoc(readDoc(t, "docs/multi-model.md"))
	for _, want := range []string{
		"## Engines", "`fugaro engines set", "`fugaro engines use", "`fugaro engines rm",
		"`fugaro engines list`", "`fugaro run --engine NAME`", "`fugaro report --by engine`", "`fugaro update`",
	} {
		if !strings.Contains(multi, want) {
			t.Errorf("docs/multi-model.md lacks %q", want)
		}
	}
	layer := readDoc(t, "docs/repo-settings.md")
	if want := "`defaults.engines` and `defaults.engine` are retired"; !strings.Contains(layer, want) {
		t.Errorf("docs/repo-settings.md lacks %q", want)
	}
}

func TestDocsEnginesReleaseNotesAskOnlyForUpdate(t *testing.T) {
	notes := readDoc(t, "docs/releases/v0.42.0.md")
	ops := notes[strings.Index(notes, "### For operators"):]
	if !strings.Contains(ops, "run `fugaro update`") {
		t.Error("the operators entry does not say to run fugaro update")
	}
	if strings.Contains(ops, "update-skills") || strings.Contains(ops, "image refresh") {
		t.Error("the operators entry names a step besides fugaro update")
	}
}

const enginesRemovedSentence = "`engines_removed` lists the engines `fugaro engines rm` removed"

func TestDocsEnginesNamesTheRemovalAndTheClear(t *testing.T) {
	for doc, wants := range map[string][]string{
		"docs/repo-settings.md": {enginesRemovedSentence, "`fugaro engines use --none`"},
		"docs/multi-model.md": {
			"`fugaro engines use --none`", "`engines_removed`",
			"needs every machine of the project on this release",
			"reaches every upgraded machine",
			"stays published while a pick or another engine's `extends` still names it",
			"launched with `--engine` on it fails when it resumes",
			"A removal alone needs no terminal", "A coding agent's session drops nothing",
			"published only at a terminal", "`added to the node: NAME`", "`replaced on the node: NAME`",
			"with the removed engine's models filled in and no `extends`",
			"took the published one; change it with `fugaro engines set`",
		},
		"docs/gcp-live-checklist.md": {
			"| 1750 |", "## Check 1750:", "# === Check 1750: guard. RE-RUN THIS BLOCK BEFORE EVERY STEP. ===",
			"fugaro engines use --none --project fugaro", "fugaro engines rm check-1750 --project fugaro",
			"engine check-1750 removed from the published policy",
		},
		"docs/engines/README.md": {"(../engines-default/README.md)"},
	} {
		text := flattenDoc(readDoc(t, doc))
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s lacks %q", doc, want)
			}
		}
	}
}
