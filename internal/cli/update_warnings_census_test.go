package cli

//fugaro:labels update

// update_warnings_census_test.go: every warning on the update screen says what
// to do or that no action is needed (D4449, R4). The warnings that predate the
// rule are named in adviceLessWarnings, which only shrinks: a new one that says
// neither fails the census.

import (
	"regexp"
	"strings"
	"testing"
)

// repeatCountRE is the count line a repeated warning ends its step with.
var repeatCountRE = regexp.MustCompile(` \(×\d+\)$`)

var adviceMarks = []string{
	"no action needed", "nothing to do", "run ", "rerun", "fugaro ", "add ", "set ", "unset", "delete",
	"remove", "edit", "push", "ask ", "fix", "again", "retry", "check ",
}

func warningSaysWhatToDo(text string) bool {
	low := strings.ToLower(text)
	for _, m := range adviceMarks {
		if strings.Contains(low, m) {
			return true
		}
	}
	return false
}

// adviceLessWarnings are the warnings the fake installation prints that say
// neither; each is the start of the text. Give one advice and delete its line.
var adviceLessWarnings = []string{
	"build.service_account is deprecated",
	"the routing table was not written: no checkout of",
	"the billing account of aurora's budget alert could not be read",
	"couldn't check origin/main's fugaro.yaml",
	"not publishing the project config: the project config is not valid",
}

func TestUpdateWarningsSayWhatToDo(t *testing.T) {
	if warningSaysWhatToDo("the billing account could not be read, so no alert is carried") {
		t.Fatal("the census accepts a warning with no advice")
	}
	if !warningSaysWhatToDo("it is stale; no action needed") {
		t.Fatal("the census refuses a warning that says no action is needed")
	}
	r := newConvergeRig(t, v7Node())
	out := screenOf(convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"}))
	seen := 0
	for _, l := range reportLines(out) {
		text, ok := strings.CutPrefix(l, "Warning: ")
		if !ok {
			continue
		}
		seen++
		if repeatCountRE.MatchString(text) {
			continue
		}
		if warningSaysWhatToDo(text) {
			continue
		}
		listed := false
		for _, p := range adviceLessWarnings {
			listed = listed || strings.HasPrefix(text, p)
		}
		if !listed {
			t.Errorf("an update warning says neither what to do nor that no action is needed: %s", text)
		}
	}
	if seen == 0 {
		t.Fatalf("the run printed no warning to census:\n%s", out)
	}
}
