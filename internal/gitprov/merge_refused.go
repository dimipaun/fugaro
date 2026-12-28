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
