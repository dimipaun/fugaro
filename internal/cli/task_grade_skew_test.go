package cli

//fugaro:labels unplaced

import ()

// task_grade_skew_test.go is E4's half of the plan's second Convention: a task
// field a strict decoder refuses on an older runner needs its "Needs fugaro
// X.Y.Z" gate in the release that adds it. The two fields are task.Spec's own
// model_grade and the importance a follow-up carries inside follow_up_of, and
// both are judged from the task rather than from a file the run will read, which
// is followUpSince's shape and not modelGradesSince's.

// TestTaskGradeSinceIsTheReleaseTheFieldsShipIn pins taskGradeSince to the
// release modelGradesSince names, which is the invariant the constant's comment
// rests on: a task that names a grade resolves it through the project layer's
// defaults.model_grades, so the release whose task reader knows the field is the
// release whose config reader knows the key it resolves through. A release that
// moved one without the other would either launch runs that die at bootstrap on
// a grade the project has no way to set, or hold back runs an image could run.

// TestTaskGradeSinceHasAReleaseBullet: taskGradeSince names a release that is
// not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does.

// TestCheckTaskGradeImage is taskGradeSince's gate for a built job image and for
// a checkout: clone workflow: either field the task carries raises the image the
// launch needs, a task carrying neither is never gated, and the boundary is the
// constant's own — one release below is refused, the constant and one above
// pass.

// TestRunRefusesATaskGradeOnAnOlderImage is taskGradeSince's gate where it
// matters: wired into the launch. A task is not written with a grade by any
// flag — the ladder's own launches file one (E10a) — so the launch that reaches
// this gate is a --retry replaying a stored task, which is the path that would
// otherwise put a spec on a job whose runner refuses it at bootstrap.
//
// Mutation (verified, run and restored): drop checkTaskGradeImage from
// freshLaunchGates — this fails, because the retry launches on the image below.
