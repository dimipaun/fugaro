package cli

//fugaro:labels doctor

import (
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func TestContinueStepIsNamedAsSpendOutsideTheBudget(t *testing.T) {
	lc := &localcfg.Config{Pause: &projectpolicy.Pause{OnExhausted: []string{"continue:team@2027-01-31T00:00:00Z", "pause"}}}
	got := doctorContinueChecks(lc)
	if len(got) != 1 || !strings.Contains(got[0].Problem, "outside the budget") || !strings.Contains(got[0].Problem, "2027-01-31") {
		t.Fatalf("doctor says %+v", got)
	}
	if len(got[0].Problem) > 140 {
		t.Errorf("the line is %d characters, over the 140 a message may take", len(got[0].Problem))
	}
	long := strings.Repeat("a", 64)
	one := continueSpendLine(&projectpolicy.Pause{OnExhausted: []string{"continue:" + long + "@2027-01-31T00:00:00Z", "halt"}})
	if len(one) > 140 || !strings.Contains(one, long) {
		t.Errorf("a 64-character token gives %d characters: %s", len(one), one)
	}
	two := continueSpendLine(&projectpolicy.Pause{OnExhausted: []string{"continue:a@2027-01-31T00:00:00Z", "continue:b@2027-01-31T00:00:00Z", "halt"}})
	if !strings.Contains(two, "2 continue steps") {
		t.Errorf("two steps read %q", two)
	}
	if doctorContinueChecks(&localcfg.Config{Pause: &projectpolicy.Pause{OnExhausted: []string{"halt"}}}) != nil {
		t.Error("a list with no continue step drew a line")
	}
}

func continuePolicy(steps ...string) *projectpolicy.Policy {
	return &projectpolicy.Policy{Pause: &projectpolicy.Pause{OnExhausted: steps}}
}

// TestAContinueStepIsAWidening: a new continue step or a later expiry is a
// loosening, so an agent session and an unattended update refuse it; an
// earlier expiry or a removal is not.
func TestAContinueStepIsAWidening(t *testing.T) {
	const soon, later = "continue:alice@2027-01-01T00:00:00Z", "continue:alice@2027-02-01T00:00:00Z"
	for _, tc := range []struct {
		name     string
		old, new *projectpolicy.Policy
		want     int
	}{
		{"a new step", continuePolicy("pause"), continuePolicy(soon, "pause"), 1},
		{"a later expiry", continuePolicy(soon, "pause"), continuePolicy(later, "pause"), 1},
		{"an earlier expiry", continuePolicy(later, "pause"), continuePolicy(soon, "pause"), 0},
		{"the same step", continuePolicy(soon, "pause"), continuePolicy(soon, "pause"), 0},
		{"a removal", continuePolicy(soon, "pause"), continuePolicy("pause"), 0},
		{"a token named twice, the far one first", continuePolicy(soon, "pause"),
			continuePolicy("continue:alice@2099-01-01T00:00:00Z", soon, "pause"), 1},
		{"removing the halt wakes a dead step", continuePolicy("halt", soon, "pause"), continuePolicy(soon, "pause"), 1},
		{"a step added behind a halt", continuePolicy("halt", "pause"), continuePolicy("halt", soon, "pause"), 0},
		{"a dead step renewed", continuePolicy("halt", soon, "pause"), continuePolicy("halt", later, "pause"), 0},
		{"a live step moved behind a halt", continuePolicy(soon, "halt"), continuePolicy("halt", soon), 0},
		{"adding a pause", continuePolicy(soon, "halt"), continuePolicy(soon, "pause", "halt"), 0},
		{"no old node block", &projectpolicy.Policy{}, continuePolicy(soon, "halt"), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := policyLoosening(tc.old, tc.new); len(got) != tc.want {
				t.Errorf("loosening = %+v, want %d", got, tc.want)
			}
		})
	}
}

func TestAContinueExpiryIsCappedAtPublish(t *testing.T) {
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	far := continuePolicy("continue:alice@2027-06-01T00:00:00Z", "pause")
	if err := continueExpiryRefusal(nil, far.Pause, now); err == nil || !strings.Contains(err.Error(), "90 days") {
		t.Errorf("a far expiry was not refused naming the cap: %v", err)
	}
	if err := continueExpiryRefusal(far, far.Pause, now); err != nil {
		t.Errorf("a step already published that far out was refused: %v", err)
	}
	twice := continuePolicy("continue:alice@2027-06-01T00:00:00Z", "continue:alice@2027-01-01T00:00:00Z", "pause")
	if err := continueExpiryRefusal(nil, twice.Pause, now); err == nil {
		t.Error("a far step listed before a near one for the same token was not refused")
	}
	if err := continueExpiryRefusal(nil, continuePolicy("continue:alice@2027-02-01T00:00:00Z", "pause").Pause, now); err != nil {
		t.Errorf("an expiry inside the cap was refused: %v", err)
	}
}
