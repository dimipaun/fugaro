package cli

//fugaro:labels review

// RA10 of docs/review-against-task, the launcher's half: `fugaro review --pr N`
// drives a pull request a run opened all the way to the task the job is handed.
//
// Everything between the two ends is real here — the command, the runs bucket
// the launcher resolves the root run out of, the branch its rows recorded, the
// stored task it reads, the image gate that decides whether the field may be
// written at all, and the task.json the job will read. The runner half is
// internal/runner's own file: the two files are one end-to-end proof split
// where the two packages meet, at the task the launcher writes.

import ()

// reviewAgainstFollowUp is a second run on the pull request: a follow-up's own
// text is what the pull request was last asked to do, and the launcher quotes
// it beside the root's task (R1).
const reviewAgainstFollowUp = "20261116-100000-bbbb"

// TestReviewAgainstTaskEndToEnd is the launcher's half: a review launched by
// hand on a pull request a run opened carries that run's task, the latest
// follow-up's own text and the plan task the root names into the task.json the
// review job reads.
//
// The launch is the command a person runs — --pr and the account — and nothing
// else: the spec is not handed in with --spec, so what the job is checked
// against is what the bucket says the pull request was written for.
