package runindex

import (
	"context"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
)

// This file is C-PLANSUM (D3709, D3710): the per-plan summary the index's fold
// keeps and the window reads, so `plan status --window` costs what a project's
// open work holds rather than what its history holds.
//
// The read it replaces is F26: one query per plan, each returning every run of
// that plan with its whole launch and record attached, so the cost grew with
// history -- 33 s over this repository's 42 plans. A summary turns that into
// one small document read per active plan (I-PLANSUM). The fold is its one
// writer, under the lease every index write holds; `plan status` reads
// summaries and never writes one, so a reader is never a second, unleased
// writer of the index (D3710, amended after review).
//
// Two things shape the shapes. **A summary is derived from runs and nothing
// else**: the fold reads the runs bucket and not a plan's graph, so a task's
// State here is the run's own `runstore.Status` and the graph-derived states
// (`blocked`, `ready`, `not-started`) are the window's to compute from the plan
// and these summaries rather than the fold's to write. **A plan with no summary
// is not an error**: an index the fold has not reached answers none for it, and
// the window reads that plan the old way and writes nothing (D3710).
//
// contract-plansum.md fixes what each side of this document may rely on.

// PlanSummaryCollection holds one PlanSummary per plan the index's entries
// name: `planSummary/<id>`. It is a collection rather than one more document
// beside the installation's Summary because the unit the window reads and the
// fold can keep fresh is a plan, and a plan's tasks are what a window draws.
const PlanSummaryCollection = "planSummary"

// PlanSummaryDocumentID is a plan's document id: the plan's own id with each
// "/" written as "_". A Firestore document id may not contain "/", and the
// segments of a plan id are `[a-z0-9][a-z0-9-]*` (`plan.IDFromPath`, the
// grammar `PLAN_WINDOW_PLAN_RE` pins in the console), so "_" never occurs in
// one and the spelling cannot collide.
func PlanSummaryDocumentID(planID string) string {
	return strings.ReplaceAll(planID, "/", "_")
}

// PlanSummaryPath is the Firestore path of a plan's summary: the document the
// fold writes and the reader reads.
func PlanSummaryPath(planID string) string {
	return PlanSummaryCollection + "/" + PlanSummaryDocumentID(planID)
}

// PlanSummary is one plan's summary: the latest run of each of the plan's tasks
// that a run worked on, keyed by the plan task id the run's launch recorded.
//
// It is what the window reads to join a plan to its runs without reading every
// run of the plan: one document, small enough to fetch whole, instead of one
// query per task whose answer carries each run's records (D3710).
type PlanSummary struct {
	// Plan is the plan's id as `plan.IDFromPath` gives it, and the key the
	// reader's answer is returned under.
	Plan string `json:"plan"`
	// UpdatedAt is when the summary was last written. It is the moment a
	// window's recent-entries query is measured from: every index entry with a
	// PlanTask changed after it is laid over the summaries, so a run launched
	// since the last fold shows (D3710).
	UpdatedAt time.Time `json:"updated_at"`
	// Tasks is one entry per plan task a run worked on, keyed by the plan task
	// id. A task with no run has no entry -- the window computes its
	// graph-derived state -- so the map is what tells "a run worked on this"
	// from "none did".
	Tasks map[string]TaskLatest `json:"tasks"`
}

// TaskLatest is the latest run that worked on one plan task, as the fold saw it
// in the index entry it folded.
//
// It is a run's own facts and not a task's derived state: State is the run's
// settled Status and Outcome is its pull request's outcome, and what the
// window makes of them -- a task is done when the outcome it carries is ready,
// D3708 -- is the window's rule, not this document's.
type TaskLatest struct {
	// RunID is the latest run's id.
	RunID string `json:"run_id"`
	// State is the run's settled status (`runstore.Status`: running, succeeded,
	// failed, unreviewed, infra_error, cancelled, halted), absent for a run
	// whose record settled none.
	State runstore.Status `json:"state,omitempty"`
	// Outcome is the run's pull request outcome (`runstore.Outcome`), absent
	// when the run recorded none.
	Outcome runstore.Outcome `json:"outcome,omitempty"`
	// PR is the pull request the run recorded, absent when it recorded none.
	PR int `json:"pr,omitempty"`
	// At is when the run last changed: the entry's own UpdatedAt. It is what
	// the quiet rule is measured against (a plan with no run in 14 days, D3709).
	At time.Time `json:"at"`
}

// PlanSummaryReader answers one plan's summary per plan id.
//
// It is a reader of its own rather than a method on Reader because the window
// reads summaries and pages and nothing else of the index does: a caller that
// wants summaries asks for them, and a reader that cannot answer -- the stub
// between C-PLANSUM and GF2, or an installation with no index -- leaves a plan
// out of the answer rather than failing the read. A plan absent from the map is
// a plan with no summary, and the window reads it the old way (D3710).
type PlanSummaryReader interface {
	// Summaries reads the summary of each plan in plans. A plan with no summary
	// is absent from the map and is not an error: only a read that could not be
	// made at all returns one.
	Summaries(ctx context.Context, plans []string) (map[string]PlanSummary, error)
}
