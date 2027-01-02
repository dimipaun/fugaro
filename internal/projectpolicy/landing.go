package projectpolicy

import "encoding/json"

// LandingPolicy is what a ready pull request needs before it may land (D4980).
type LandingPolicy string

// From the strictest to the loosest.
const (
	LandingManual          LandingPolicy = "manual"
	LandingSignedAll       LandingPolicy = "signed-all"
	LandingSignedSensitive LandingPolicy = "signed-sensitive"
	LandingInJob           LandingPolicy = "in-job"

	// DefaultLandingPolicy is for a node that was read and does not hold the key.
	// A node that is missing or cannot be read is manual: ask Policy.Landing.
	DefaultLandingPolicy = LandingSignedSensitive
)

var landingRank = map[LandingPolicy]int{LandingManual: 0, LandingSignedAll: 1, LandingSignedSensitive: 2, LandingInJob: 3}

// Effective is the policy p asks for: unset is the default, and a value this
// release does not know is manual.
func (p LandingPolicy) Effective() LandingPolicy {
	if p == "" {
		return DefaultLandingPolicy
	}
	if _, ok := landingRank[p]; !ok {
		return LandingManual
	}
	return p
}

// Landing is the policy of the published node p, manual where there is none.
func (p *Policy) Landing() LandingPolicy {
	if p == nil {
		return LandingManual
	}
	return p.LandingPolicy.Effective()
}

// Looser reports whether p lands more than o.
func (p LandingPolicy) Looser(o LandingPolicy) bool {
	return landingRank[p.Effective()] > landingRank[o.Effective()]
}

// Valid reports whether a person may write p: one of the four, or nothing.
func (p LandingPolicy) Valid() bool {
	_, ok := landingRank[p]
	return p == "" || ok
}

// decodeLandingPolicy never refuses the node: what cannot be read is manual, a
// null or an empty word too, and an unknown word is kept so a publish writes it
// back.
func decodeLandingPolicy(raw json.RawMessage) LandingPolicy {
	var s string
	if json.Unmarshal(raw, &s) != nil || s == "" {
		return LandingManual
	}
	return LandingPolicy(s)
}
