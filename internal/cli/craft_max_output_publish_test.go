package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func maxOutputNode(cs config.Crafts) *projectpolicy.Policy {
	return &projectpolicy.Policy{Crafts: &cs}
}

func maxOutputCrafts(coder, review int64) config.Crafts {
	return config.Crafts{Coder: config.Craft{MaxOutputTokens: coder}, Review: config.Craft{MaxOutputTokens: review}}
}

func checkMaxOutputLoosening(t *testing.T, old, new *projectpolicy.Policy, want ...string) {
	t.Helper()
	var got []string
	for _, c := range policyLooseningBetween(old, new, nil) {
		got = append(got, c.Member+" "+c.Was+" -> "+c.Now)
	}
	if strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Errorf("loosening = %q, want %q", got, want)
	}
}

func TestCraftMaxOutputFirstSetIsALoosening(t *testing.T) {
	// review and merge_judge inherit the coder's, so they are first values too.
	checkMaxOutputLoosening(t, &projectpolicy.Policy{}, maxOutputNode(maxOutputCrafts(1000, 0)),
		"crafts coder.max_output_tokens (not set) -> 1000",
		"crafts review.max_output_tokens (not set) -> 1000",
		"crafts merge-judge.max_output_tokens (not set) -> 1000",
		"crafts test-selector.max_output_tokens (not set) -> 1000")
}

func TestCraftMaxOutputRaiseIsALoosening(t *testing.T) {
	// A craft's first own value above the inherited one is a raise as well.
	checkMaxOutputLoosening(t, maxOutputNode(maxOutputCrafts(1000, 0)), maxOutputNode(maxOutputCrafts(1000, 2000)),
		"crafts review.max_output_tokens 1000 -> 2000")
}

func TestCraftMaxOutputRemovalIsALoosening(t *testing.T) {
	want := []string{
		"crafts coder.max_output_tokens 1000 -> (not set)",
		"crafts review.max_output_tokens 1000 -> (not set)",
		"crafts merge-judge.max_output_tokens 1000 -> (not set)",
		"crafts test-selector.max_output_tokens 1000 -> (not set)",
	}
	old := maxOutputNode(maxOutputCrafts(1000, 0))
	checkMaxOutputLoosening(t, old, maxOutputNode(config.Crafts{}), want...)
	checkMaxOutputLoosening(t, old, &projectpolicy.Policy{}, want...)
}

func TestCraftMaxOutputCutIsNoLoosening(t *testing.T) {
	old := maxOutputNode(maxOutputCrafts(1000, 2000))
	checkMaxOutputLoosening(t, old, maxOutputNode(maxOutputCrafts(500, 900)))
	// Dropping an own value for a smaller inherited one is a cut.
	checkMaxOutputLoosening(t, old, maxOutputNode(maxOutputCrafts(1000, 0)))
	checkMaxOutputLoosening(t, old, old)
}

func TestGrantOnlyIsFalseForACraftMaxOutputRaise(t *testing.T) {
	granted := maxOutputNode(maxOutputCrafts(2000, 0))
	granted.Credentials = &projectpolicy.Credentials{Backoff: &projectpolicy.Backoff{Initial: "2s", Cap: "30s"}}
	m := &policyMigration{node: maxOutputNode(maxOutputCrafts(1000, 0)), pub: &policyPublish{pol: granted}}
	if m.grantOnly(m.loosening()) {
		t.Errorf("grantOnly() = true: %+v", m.loosening())
	}
	if m.accountChoiceOnly(m.loosening()) {
		t.Errorf("accountChoiceOnly() = true: %+v", m.loosening())
	}
}
