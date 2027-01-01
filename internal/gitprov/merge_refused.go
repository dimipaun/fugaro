package gitprov

import (
	"context"
	"errors"
)

// ErrMergeRefused is a merge the host definitely refused: retrying the same
// head gets the same answer, so it is a person's and not an outage.
var ErrMergeRefused = errors.New("the host refused the merge")

// MethodMerger is implemented by a provider that can merge by a named method.
type MethodMerger interface {
	// MergeBy is Provider.Merge with method "merge", "squash" or "rebase";
	// "" leaves it to the host, as Merge does.
	MergeBy(ctx context.Context, number int, expectedHeadSHA, method string) error
}

// MergeOutcome is what the one call of a host whose merge names no head came to.
type MergeOutcome string

const (
	MergeDone    MergeOutcome = "merged"
	MergeAlready MergeOutcome = "already-merged" // merged before this call, which wrote nothing
	// MergeStarted is Bitbucket's 202: it goes on merging by itself.
	MergeStarted MergeOutcome = "started"
	// MergeUnknown is a call whose answer was lost or unreadable: it may have
	// merged. It is never asked again here; the caller reads the pull request.
	MergeUnknown MergeOutcome = "unknown"
)
