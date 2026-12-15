package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"
)

const enginesOrderSentence = "Order, lowest to highest: the project default, a path rule, the repository's own entry, a rule that names the repository, then `--engine`."

func TestDocsEnginesNamesTheOrder(t *testing.T) {
	multi := flattenDoc(readDoc(t, "docs/multi-model.md"))
	layer := flattenDoc(readDoc(t, "docs/project-layer.md"))
	for name, doc := range map[string]string{"docs/multi-model.md": multi, "docs/project-layer.md": layer} {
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
	layer := readDoc(t, "docs/project-layer.md")
	for _, want := range []string{"`defaults.engines`", "`defaults.engine`"} {
		if !strings.Contains(layer, want) {
			t.Errorf("docs/project-layer.md lacks %q", want)
		}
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
