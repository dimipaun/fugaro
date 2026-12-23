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
}

// ErrFollowUpRefused is a launcher's refusal to follow the pull request up: the
// intent is abandoned, not re-issued. Wrap it with the reason.
var ErrFollowUpRefused = errors.New("orchestrator: the follow-up was refused")

// FollowUpLauncher starts exactly the run the request names, under its run id,
// for the pull request Spec.PR, building its task from Spec and the chain of
// runs it resolves on that pull request. Any error but ErrFollowUpRefused
// leaves the committed intent to be re-issued with the same run id.
type FollowUpLauncher interface {
	LaunchFollowUp(ctx context.Context, req FollowUpRequest) error
}
