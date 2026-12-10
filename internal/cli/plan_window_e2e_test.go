package cli

//fugaro:labels plan

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// TestPlanWindowReadsSummariesOnly is I-PLANSUM's acceptance: the window reads
// the per-plan summaries the fold keeps -- one summary read per active plan and
// one recent-entries query -- and makes no per-plan run query once every plan
// has a summary, whatever the index holds. It is the cost D3710 exists to
// remove: the read it replaces made one query per plan, each returning every
// run of that plan with its records attached, so a project of 42 plans cost 33
// seconds and grew with its history (F26).
//
// The scale is the one the spec fixes: 42 plans, this repository's own docs
// tree (A3), at 100 and at 10,000 indexed runs. The counts are the same at both,
// which is the whole point -- the window is bounded by the open work a project
// holds and not by what it has ever run. A run launched after the last fold is
// laid over the summaries by the one recent-entries query, so the read shows it
// without a per-plan query for any plan.
//
// Mutation caught: the window reading summaries from C-PLANSUM's stub, which
// answered none for every plan and sent every plan down the per-plan query; and
// a summary read that degraded to the old way, which is the same cost back.
func TestPlanWindowReadsSummariesOnly(t *testing.T) {
	for _, runs := range []int{100, 10000} {
		t.Run(fmt.Sprintf("%d runs", runs), func(t *testing.T) {
			planStatusRig(t, statusGraphTasks(1))
			idx := installPlanSummaryIndex(t)
			dir := checkoutDir(t)

			// 42 plans, each one task, each with a summary the fold wrote. The
			// plan the rig wrote keeps the id "plan"; the other 41 are written
			// beside it under distinct ids.
			const (
				planCount = 42
				taskID    = "T0000" // statusGraphTasks(1)'s only node
			)
			planIDs := []string{"plan"}
			for i := 1; i < planCount; i++ {
				id := fmt.Sprintf("p%03d", i)
				writeCheckoutFile(t, dir, filepath.Join("docs", id+".graph.json"), statusGraphTasks(1))
				planIDs = append(planIDs, id)
			}

			folded := time.Now().UTC().Add(-time.Hour)
			summaryRun := "20260101-000000-aaaa"
			for _, id := range planIDs {
				seedSummary(t, idx, id, folded, map[string]runindex.TaskLatest{
					id + "/" + taskID: {RunID: summaryRun, State: runstore.StatusRunning, At: folded.Add(-time.Minute)},
				})
			}

			// The history the old read walked: every run older than the fold, so
			// the recent-entries query covers none of them and the summaries alone
			// answer every plan.
			old := folded.Add(-24 * time.Hour)
			for i := 0; i < runs; i++ {
				seedIndexRun(t, fmt.Sprintf("20060101-%06d-%04x", i, i),
					planIDs[i%len(planIDs)]+"/"+taskID,
					&runstore.Record{Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, FinishedAt: &old})
			}

			// A run launched after the last fold: it is in no summary, and it shows
			// through the one recent-entries query -- its task reads done, which is
			// how the window counts a run whose pull request no lookup confirmed
			// (D3708). Its pull request is asked about by no follow-up query,
			// because the task it closes is not one the window draws.
			late := folded.Add(time.Minute)
			seedIndexRun(t, runDay()+"-235959-ffff", "plan/"+taskID, &runstore.Record{
				Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
				FinishedAt: &late, PR: &runstore.PRRef{Number: 9},
			})

			got, _ := planWindowJSON(t, "--window", "--no-merges")
			if got.Quiet != nil {
				t.Errorf("quiet = %+v, want none: every plan holds a running task", got.Quiet)
			}
			if len(got.Plans) != planCount {
				t.Fatalf("the window drew %d plans, want %d", len(got.Plans), planCount)
			}
			done := 0
			for _, p := range got.Plans {
				done += p.DoneCount
			}
			if done != 1 {
				t.Errorf("done_count over the window = %d, want 1: the run launched after the fold shows", done)
			}

			// One summary read over the active plans, then one recent-entries query,
			// and no per-plan run query at all: the read cannot cost what the
			// history holds.
			calls := idx.summaryQueries()
			if len(calls) != 1 || len(calls[0]) != planCount {
				t.Errorf("Summaries was asked %v, want one call over the %d active plans", calls, planCount)
			}
			byPlan, recent := 0, 0
			for _, q := range planIndexFakeFor(t).planIndexQueries() {
				switch {
				case q.PlanPrefix != "":
					byPlan++
				case !q.UpdatedAfter.IsZero():
					recent++
					if !q.UpdatedAfter.Equal(folded) {
						t.Errorf("the recent query is bounded at %v, want the oldest summary's %v", q.UpdatedAfter, folded)
					}
				}
			}
			if byPlan != 0 || recent != 1 {
				t.Errorf("over %d runs the read made %d per-plan and %d recent-entries queries, want 0 and 1",
					runs, byPlan, recent)
			}
		})
	}
}
