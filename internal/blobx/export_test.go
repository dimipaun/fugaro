package blobx

import (
	"context"
	"time"

	"golang.org/x/oauth2"
)

// CopyBounded exposes copyBounded to the blobx_test package. PutFile refuses a
// source that is not a regular file before it copies anything, so the two
// bounds the copy carries — the size it is given plus one byte, and the
// context — are only reachable, with a source that stalls or never ends, at
// the helper itself.
var CopyBounded = copyBounded

// RunTokenSourceAt exposes RunTokenSource with its clock replaced, so a test
// can stand at a token's expiry without waiting for it: the refresh rule is
// about when a token is replaced and not about how long a run lives.
func RunTokenSourceAt(ctx context.Context, fetch RunTokenFetcher, now func() time.Time) oauth2.TokenSource {
	s := RunTokenSource(ctx, fetch).(*runTokenSource)
	s.now = now
	return s
}

// SetLinkFile replaces the hard link placeVerified places a download with, and
// returns the function that puts os.Link back. It is how a test reaches the
// fallback for a filesystem without hard links — an O_EXCL create plus a copy,
// which carries the same no-replace promise — without such a filesystem.
func SetLinkFile(fn func(oldname, newname string) error) (restore func()) {
	old := linkFile
	linkFile = fn
	return func() { linkFile = old }
}
