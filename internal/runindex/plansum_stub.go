package runindex

import "context"

// plansum_stub.go is the PlanSummaryReader every read gets until the fold's
// real one lands (GF2): it answers no summary for every plan.
//
// That is the read of an index that has not folded a plan yet, which the window
// already has a path for -- it reads such a plan the old way and writes nothing
// (D3710) -- so a build between C-PLANSUM and GF2 behaves as one whose fold has
// reached no plan. I-PLANSUM deletes this file once firestoreReader.Summaries
// exists.
type NoPlanSummaries struct{}

// Summaries answers no summary for every plan.
func (NoPlanSummaries) Summaries(context.Context, []string) (map[string]PlanSummary, error) {
	return map[string]PlanSummary{}, nil
}
