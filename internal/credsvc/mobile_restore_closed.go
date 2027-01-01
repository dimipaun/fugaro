package credsvc

import (
	"context"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/mobilesession"
)

// MobileRestoreClosures reads and clears the mark an admin's disconnect leaves on a
// person (mobilesession.RestoreClosedPath). The CLI writes it.
type MobileRestoreClosures interface {
	// Closed reports whether the person's restores are closed, with the tag Open
	// clears this very mark by.
	Closed(ctx context.Context, address string) (tag string, closed bool, err error)
	// Open clears the mark the tag names, and fails if another disconnect has
	// replaced it since.
	Open(ctx context.Context, address, tag string) error
}

type rtdbRestoreClosures struct {
	db   creds.DB
	path func(address string) (string, error)
}

// NewMobileRestoreClosures is the store a deployment wires, over the installation's
// database.
func NewMobileRestoreClosures(db creds.DB) MobileRestoreClosures {
	return rtdbRestoreClosures{db: db, path: mobilesession.RestoreClosedPath}
}

func (c rtdbRestoreClosures) Closed(ctx context.Context, address string) (string, bool, error) {
	path, err := c.path(address)
	if err != nil {
		return "", false, err
	}
	tag, found, err := c.db.GetETag(ctx, path, nil)
	if err != nil {
		return "", false, &mobileStoreFault{Path: path, Err: err}
	}
	return tag, found, nil
}

func (c rtdbRestoreClosures) Open(ctx context.Context, address, tag string) error {
	path, err := c.path(address)
	if err != nil {
		return err
	}
	if err := c.db.PutIfMatch(ctx, path, tag, nil); err != nil {
		return &mobileStoreFault{Path: path, Err: err}
	}
	return nil
}
