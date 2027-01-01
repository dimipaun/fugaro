package projectpolicy

import (
	"encoding/json"
	"maps"
	"strconv"
	"testing"
)

// An unreadable or unknown landing policy is the strictest, and never refuses
// the node: a newer release may write a value this one does not know.
func TestLandingPolicyDecode(t *testing.T) {
	for raw, want := range map[string]LandingPolicy{
		`"in-job"`: LandingInJob, `"signed-all"`: LandingSignedAll, `"later"`: LandingManual,
		`7`: LandingManual, `{"a":1}`: LandingManual, `null`: LandingManual, `""`: LandingManual,
	} {
		node := []byte(`{"version":` + strconv.Itoa(Version) + `,"budget":{"mode":"observe"},"landing_policy":` + raw + `}`)
		for name, decode := range map[string]func([]byte) (*Policy, bool, error){"reader": Decode, "writer": DecodeStrict} {
			p, _, err := decode(node)
			if err != nil {
				t.Fatalf("%s %s: %v", name, raw, err)
			}
			if len(p.UnknownKeys) != 0 || p.LandingPolicy.Effective() != want {
				t.Errorf("%s %s: %v %q, want %q", name, raw, p.UnknownKeys, p.LandingPolicy.Effective(), want)
			}
		}
	}
	// A value this release does not know survives a round trip.
	p, _, err := Decode([]byte(`{"version":` + strconv.Itoa(Version) + `,"budget":{"mode":"observe"},"landing_policy":"later"}`))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(p); !json.Valid(b) || p.LandingPolicy != "later" {
		t.Errorf("value lost: %q", p.LandingPolicy)
	}
}

// The reader of the release before the key ignores it.
func TestLandingPolicyOldReaderIgnores(t *testing.T) {
	keys := maps.Clone(KnownTopLevelKeys)
	delete(keys, "landing_policy")
	raw := []byte(`{"version":` + strconv.Itoa(Version) + `,"budget":{"mode":"observe"},"landing_policy":"in-job"}`)
	p, _, err := decodeWithKeys(raw, keys)
	if err != nil || len(p.UnknownKeys) != 1 {
		t.Fatalf("p=%+v err=%v", p, err)
	}
}

func TestLandingPolicyOrder(t *testing.T) {
	order := []LandingPolicy{LandingManual, LandingSignedAll, LandingSignedSensitive, LandingInJob}
	for i, a := range order {
		for j, b := range order {
			if a.Looser(b) != (i > j) {
				t.Errorf("%s looser than %s = %v", a, b, a.Looser(b))
			}
		}
	}
	if LandingPolicy("").Looser(DefaultLandingPolicy) || DefaultLandingPolicy.Looser("") {
		t.Error("unset is not compared as the default")
	}
}
