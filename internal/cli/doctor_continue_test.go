package cli

//fugaro:labels doctor

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func TestContinueStepIsNamedAsSpendOutsideTheBudget(t *testing.T) {
	lc := &localcfg.Config{Pause: &projectpolicy.Pause{OnExhausted: []string{"continue:team@2027-01-31T00:00:00Z", "pause"}}}
	got := doctorContinueChecks(lc)
	if len(got) != 1 || !strings.Contains(got[0].Problem, "spend outside the budget") || !strings.Contains(got[0].Problem, "2027-01-31") {
		t.Fatalf("doctor says %+v", got)
	}
	if len(got[0].Problem) > 140 {
		t.Errorf("the line is %d characters, over the 140 a message may take", len(got[0].Problem))
	}
	if doctorContinueChecks(&localcfg.Config{Pause: &projectpolicy.Pause{OnExhausted: []string{"halt"}}}) != nil {
		t.Error("a list with no continue step drew a line")
	}
}
