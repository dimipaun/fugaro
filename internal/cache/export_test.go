package cache

import (
	"context"
	"io"
	"path/filepath"
	"time"

	"gocloud.dev/blob"
)

// Extract is extract without a deadline, for the archive tests; Restore,
// the only production caller, passes its own context.
func Extract(r io.Reader, roots []Root, maxBytes int64) error {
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

// Roots pairs each path with its parent directory as the base, for tests
// that care about no link above the root.
func Roots(paths ...string) []Root {
	out := make([]Root, len(paths))
	for i, p := range paths {
		out[i] = Root{Path: p, Base: filepath.Dir(p)}
	}
	return out
}

// SetExtractHook sets the hook extract runs between a root's link check and
// its opening, and returns a function that removes it.
func SetExtractHook(f func(component string)) func() {
	extractHook = f
	return func() { extractHook = nil }
}
