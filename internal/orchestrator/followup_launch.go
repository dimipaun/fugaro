package orchestrator

import (
	"context"
	"errors"
)

// FollowUpRequest is one follow-up: the item, the run id already committed for
// it, and the attempt's spec, which names the pull request (Spec.PR).
type FollowUpRequest struct {
	Item  WorkItem
	RunID string
	Spec  Spec
	// Retry asks for the run only on a pull request nobody else moved: it is a
	// further attempt under one approval, or the ladder's escalate.
	Retry bool
	// First is the run of the first attempt under the approval a further attempt
	// spends: the commit it started from is one the person's approval stands on.
	// It is empty for the ladder's escalate.
	First string
	// Own is every run the state records for the item, which Retry is judged by.
	Own []string
}

// ErrFollowUpRefused is a launcher's refusal to follow the pull request up: the
// intent is abandoned, not re-issued. Wrap it with the reason.
var ErrFollowUpRefused = errors.New("orchestrator: the follow-up was refused")

// ErrFollowUpBusy is a follow-up that cannot start yet: a run is going on the
// pull request, a pause stands, the branch lock is held, or one of those could
// not be read. The intent stays and a later cycle asks again under the same run
// id. A retry whose pull request could not be read has no intent yet, and is
// planned again.
var ErrFollowUpBusy = errors.New("orchestrator: the follow-up cannot start yet")

// FollowUpLauncher starts exactly the run the request names, under its run id,
// for the pull request Spec.PR, building its task from Spec and the chain of
// runs it resolves on that pull request. Any error but ErrFollowUpRefused
// leaves the committed intent to be re-issued with the same run id.
type FollowUpLauncher interface {
	LaunchFollowUp(ctx context.Context, req FollowUpRequest) error
}

// FollowUpPreparer is TaskPreparer for a FollowUpLauncher. It refuses what
// LaunchFollowUp refuses, in the same errors.
type FollowUpPreparer interface {
	PrepareFollowUp(ctx context.Context, req FollowUpRequest) (StoredTask, error)
}
