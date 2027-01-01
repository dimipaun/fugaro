package projectpolicy

import (
	"strconv"
	"testing"
)

// Only a node that was read and does not hold the key takes the default; what
// is missing, null, unreadable or unknown is manual, and a stored value stays.
func TestLandingPolicyDefault(t *testing.T) {
	if got := (*Policy)(nil).Landing(); got != LandingManual {
		t.Errorf("no node: %q", got)
	}
	for member, want := range map[string]LandingPolicy{
		"":                                     LandingSignedSensitive,
		`,"landing_policy":null`:               LandingManual,
		`,"landing_policy":""`:                 LandingManual,
		`,"landing_policy":7`:                  LandingManual,
		`,"landing_policy":"later"`:            LandingManual,
		`,"landing_policy":"manual"`:           LandingManual,
		`,"landing_policy":"signed-all"`:       LandingSignedAll,
		`,"landing_policy":"signed-sensitive"`: LandingSignedSensitive,
		`,"landing_policy":"in-job"`:           LandingInJob,
	} {
		p, _, err := Decode([]byte(`{"version":` + strconv.Itoa(Version) + `,"budget":{"mode":"observe"}` + member + `}`))
		if err != nil {
			t.Fatalf("%s: %v", member, err)
		}
		if got := p.Landing(); got != want {
			t.Errorf("%s: %q, want %q", member, got, want)
		}
	}
}
