// Package escalation is what is left of the outer loop's ladder: the words its
// stored ledgers are read by, and the engine picker the daemon uses. Nothing
// decides by rungs any more.
package escalation

import "slices"

// Rung is one step of the ladder, cheapest first: rebase, resume, one stronger
// pass, merge with follow-ups, split. It is "rung" and not "tier" because
// internal/tier already means trivial/small/medium/large (D2033, F5).
type Rung string

const (
	// R0 is the cheap first step: rebase onto the latest base, resolve the
	// conflicts, re-run the tests (spec.md "Tier 0"). It never merges
	// directly: the head its run pushes is reviewed first, because the rebase
	// run is an agent and can push anything (D2043, G13).
	R0 Rung = "R0"
	// R1 is today's behaviour: the item goes back to its normal recipe loop
	// (spec.md "Tier 1"). It is the ladder's floor and not an escalation.
	R1 Rung = "R1"
	// R2 is the one stronger single pass: the `escalate` recipe, launched at
	// most once per item, on a model grade above the item's own (spec.md
	// "Tier 2", E5).
	R2 Rung = "R2"
	// R3 is the merge with follow-ups, and it is a merge only under D1245's
	// deterministic gate: a rung 3 that the gate refuses waits for a person
	// (D2030, D2037, E10b).
	R3 Rung = "R3"
	// R4 is D1246's split: the branch is kept, the blocker the judge named
	// becomes the scope of smaller tasks, and the same spec is never
	// relaunched (spec.md "Tier 4").
	R4 Rung = "R4"
)

// Rungs is the whole vocabulary, cheapest first. It is closed: a value outside
// it is refused where it is written, never matched as an unknown rung later.
var Rungs = []Rung{R0, R1, R2, R3, R4}

// KnownRung reports whether r is one of Rungs. The zero Rung — an item that
// has entered none — is not.
func KnownRung(r Rung) bool { return slices.Contains(Rungs, r) }

// MaxRebases is how many rung 0 runs one item could spend (D2042, G4), so how
// many its log may name.
const MaxRebases = 2
