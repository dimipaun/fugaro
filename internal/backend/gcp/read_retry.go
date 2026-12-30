package gcp

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"

	"google.golang.org/api/googleapi"
)

// readBackoff is how long a read refused for quota waits before each retry: a
// read gets len(readBackoff)+1 tries and the longest wait is the sum, about half
// a minute. The Cloud Run Admin API's read quota is per minute and per region, so
// a read refused for it is one a short wait answers, and a command that gave up
// at once (a launch refusing in three seconds on "listing jobs") made the
// person retry by hand, which is the load that refused it.
var readBackoff = []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}

// readWaitCap is the longest wait a 429's Retry-After may ask for: a longer one
// is ignored for the backoff, not waited out as a silent minute.
const readWaitCap = 30 * time.Second

// sleepFor waits d or until ctx ends. A var so a test does not spend the time.
var sleepFor = func(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// doer is a Cloud Run read call: the generated client's Do.
type doer[T any] interface {
	Do(opts ...googleapi.CallOption) (T, error)
}

// retryRead runs a read and repeats it, with backoff, while the API answers an
// Unavailable status. A 5xx keeps to RetryTransport's shorter waits: only a
// quota is known to need the longer ones. Only reads go through it: a launch or
// a cancel is not repeated behind the caller's back. noWait repeats at once, for
// fakes.
func retryRead[T any](ctx context.Context, noWait bool, c doer[T]) (T, error) {
	for i := 0; ; i++ {
		v, err := c.Do()
		var ge *googleapi.Error
		if err == nil || !errors.As(err, &ge) || !Unavailable(ge.Code) {
			return v, err
		}
		backoff, limit := readBackoff, readWaitCap
		if ge.Code != http.StatusTooManyRequests {
			backoff, limit = briefBackoff, briefBackoff[len(briefBackoff)-1]
		}
		if i >= len(backoff) {
			return v, err
		}
		wait := backoff[i] + rand.N(time.Second)
		if s, perr := strconv.Atoi(ge.Header.Get("Retry-After")); perr == nil && s > 0 {
			if ra := time.Duration(s) * time.Second; ra > wait && ra <= limit {
				wait = ra
			}
		}
		if noWait {
			wait = 0
		}
		// As in RetryTransport: a wait past the deadline would hide this answer.
		if d, ok := ctx.Deadline(); ok && time.Until(d) <= wait {
			return v, err
		}
		if serr := sleepFor(ctx, wait); serr != nil {
			var zero T
			return zero, serr
		}
	}
}
