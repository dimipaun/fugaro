package access

import (
	"context"
	"fmt"

	"github.com/dimipaun/fugaro/internal/rtdb"
)

// WriteAccounts writes the map, conditional on the ETag of the read it was
// judged against: a map that moved since is rtdb.ErrPrecondition. It refuses a
// list ReadAccounts would refuse, because one bad row stops every follow-up
// that asks.
func WriteAccounts(ctx context.Context, db *rtdb.Client, list []Account, etag string) error {
	if err := checkAccounts(list); err != nil {
		return fmt.Errorf("writing %s, %w", PathAccounts, err)
	}
	if err := db.PutIfMatch(ctx, PathAccounts, etag, accountsDoc{Accounts: list}); err != nil {
		return fmt.Errorf("writing %s: %w", PathAccounts, err)
	}
	return nil
}
