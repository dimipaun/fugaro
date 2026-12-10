package cli

//fugaro:labels unplaced

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/task"
)

// dead_keys_skew_test.go is DK2's half of lift L8, the module the plan calls
// dead-keys: L13's two grade models left a repository's file with the rest of
// the lift (config.LiftedKeys), and unlike every other lifted key they are
// refused rather than noted, from release A and on the default branch alone
// (R2, R11).

// deadGradeModels is a file block writing one of L13's keys, the value being
// an ordinary model ID so nothing in this block is what a test refuses.
const deadGradeModels = "model_grades:\n  strong: { model: anthropic/claude-sonnet-5.5 }\n"

// deadKeysSpec is the launch the checks below are called with: the workflow
// l8Checkout's job carries, so the checkout is the one the gate reads.
func deadKeysSpec() *task.Spec {
	return &task.Spec{Version: 1, RunID: "20261124-100000-abcd", Repo: "acme/other",
		Ref: "main", Workflow: "svc", Task: "x"}
}

// hasMessage is has for a problem with no Path of its own: C1's sentence names
// the key it is about, so the resolution's lines carry none (LiftedKey.Why).
func hasMessage(ps []config.Problem, sub string) bool {
	for _, p := range ps {
		if strings.Contains(p.Message, sub) {
			return true
		}
	}
	return false
}

// TestModelGradesSkewReadsTheLayer is the first half of DK2's acceptance: the
// grade keys have one home — the project layer's defaults.model_grades — so a
// repository's own model_grades is no skew trigger at all. A file that writes
// the two grades and nothing else asks an older image for nothing and is
// printed no note about them, and one that writes them beside a lifted key
// still trips the gate on that key: the grades are dropped from the trigger's
// own read and not from the read itself.
//
// What the file's grades are is a refusal instead, on the default branch alone
// (TestDefaultBranchRefusesModelGrades below): the merge has dropped a
// repository's grade since G3, so no run reads the line and no image is owed
// anything for it.

// TestDefaultBranchRefusesModelGrades is the rest of DK2's acceptance (R2,
// R11): a repository's file that still writes one of L13's grade models is
// refused on the default branch — at a launch whatever the job image, and at
// `fugaro validate` — with the sentence the key's own row carries, and every
// other ref keeps the drop and the note the lift has made since G3, so the
// same file on a branch is named and not refused.

// validateHere runs `fugaro validate --json` on the working directory's own
// fugaro.yaml and parses what it printed: the checkout is the subject, which is
// what decides whether the file is the default branch's own.
func validateHere(t *testing.T) (validateOutput, error) {
	t.Helper()
	out, _, err := execute(t, "validate", "--json")
	var doc validateOutput
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("output %q: %v", out, jerr)
	}
	return doc, err
}
