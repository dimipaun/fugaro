package cli

//fugaro:labels unplaced

import (
	"os"
	"strings"
	"testing"
)

// TestDocsContextRefIsNamed pins the launcher's side of the pinned-context
// grammar in the doc, the flag help and the working skill.
func TestDocsContextRefIsNamed(t *testing.T) {
	doc, err := os.ReadFile("../../docs/cross-repo-context/context-ref-grammar.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), "stores `owner/name@<sha>` and prints `ref -> sha`") {
		t.Error("the grammar doc does not say the launcher stores owner/name@<sha> and prints ref -> sha")
	}
	skill, err := os.ReadFile("../../plugin/skills/working/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(skill), "`--context owner/name@ref`") {
		t.Error("the working skill does not name --context owner/name@ref")
	}
	if f := NewRootCmd(); true {
		run, _, _ := f.Find([]string{"run"})
		if h := run.Flags().Lookup("context").Usage; !strings.Contains(h, "owner/name@ref") {
			t.Errorf("the --context help does not name @ref: %q", h)
		}
		if h := run.Flags().Lookup("context").Usage; strings.Contains(h, "Bitbucket") {
			t.Errorf("the --context help still mentions Bitbucket, which is no longer refused: %q", h)
		}
	}
}
