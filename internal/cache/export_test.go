package cache

import (
	"context"
	"io"
	"time"

	"gocloud.dev/blob"
)

// Extract is extract without a deadline, for the archive tests; Restore,
// the only production caller, passes its own context.
func Extract(r io.Reader, roots []string, maxBytes int64) error {
	return extract(context.Background(), r, roots, maxBytes)
}

// SetObjectCreated replaces the creation-time seam RestoreNewest orders by,
// for tests off GCS where there is no creation time and Touch does nothing
// (F3), and returns a function restoring the default.
func SetObjectCreated(f func(o *blob.ListObject) time.Time) func() {
	prev := objectCreated
	objectCreated = f
	return func() { objectCreated = prev }
}
