package backend

import "context"

// LocalCapacity is what placement asks the local machine before a launch
// (D4528).
type LocalCapacity interface {
	// Free is Docker's total memory less the running Fugaro containers' limits,
	// and how many of those run.
	Free(ctx context.Context) (memBytes int64, running int, err error)
}
