package escalation

import "slices"

// Reason is why the ladder entered the rung it answers with. It is a closed
// code and not a sentence: the ledger records it verbatim and the digest
// counts it (E7, E12, G8), so it holds no path, no finding text and no model.
// Reasons is the whole vocabulary, and KnownReason is what a writer asks
// before it stores one.
type Reason string

const (
	// ReasonAge is a time threshold: rung 2's own hours or the hard ceiling.
	ReasonAge Reason = "age"
	// ReasonAttempts is rung 2's count of the item's normal runs.
	ReasonAttempts Reason = "attempts"
	// ReasonCost is the optional cost ceiling (D2038, G9).
	ReasonCost Reason = "cost"
	// ReasonChurnNew is a reviewer raising new minor findings every round,
	// which the spec sends straight to rung 3 "whatever the clock says".
	ReasonChurnNew Reason = "churn_new"
	// ReasonChurnSame is the same unresolved finding repeating: rung 2 once,
	// then D1246's split (D2036).
	ReasonChurnSame Reason = "churn_same"
	// ReasonHotfix is Hotfix's own row: no runs before rung 2 and the
	// strongest grade, because the mode is production on fire (spec.md).
	ReasonHotfix Reason = "hotfix"
	// ReasonCriticalPath is a time threshold that fired only because the item
	// blocks other work and the factor halved it (D2032, F15).
	ReasonCriticalPath Reason = "critical_path"
	// ReasonRebase is rung 0: the item is stalled at a head its rebase has
	// not run at yet, and the cheap step comes before any escalation
	// (spec.md "Tier 0").
	ReasonRebase Reason = "rebase"
	// ReasonR2Clean is the merge after the one rung 2 run, whose review left
	// nothing blocking: the spec's "If the review is clean, merge"
	// (spec.md "Tier 2", F17).
	ReasonR2Clean Reason = "r2_clean"
	// ReasonR2Findings is rung 3 straight after the one rung 2 run, whose
	// review still leaves blocking findings (spec.md "Tier 3", D2036).
	ReasonR2Findings Reason = "r2_findings"
)

// Reasons is the whole vocabulary: the seven the plan names, then the three
// the plan describes without naming a code — the cheap step, and what the one
// rung 2 run left behind. It is closed, and in the order above so the two
// groups stay readable: a reason outside it is refused where it is written
// (KnownReason), never stored as a string nothing can place (E7, G8).
var Reasons = []Reason{
	ReasonAge, ReasonAttempts, ReasonCost,
	ReasonChurnNew, ReasonChurnSame, ReasonHotfix, ReasonCriticalPath,
	ReasonRebase, ReasonR2Clean, ReasonR2Findings,
}

// KnownReason reports whether r is one of Reasons. The zero Reason — a
// transition with no cause recorded — is not.
func KnownReason(r Reason) bool { return slices.Contains(Reasons, r) }
