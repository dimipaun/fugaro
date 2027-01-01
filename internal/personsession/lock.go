package personsession

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/dimipaun/fugaro/internal/filelock"
)

// lockWait bounds the wait: a suspended process keeps its lock. It is longer than
// the three calls a slow refresh makes under it.
var lockWait = 3*callTimeout + 10*time.Second

// lockProject takes the lock a project's session is changed under, waiting for
// whichever process holds it. Two refreshes with one token would end the session.
func lockProject(ctx context.Context, gcpProject string) (release func(), err error) {
	// The item's name rules are the file's: no separator can be in it.
	item, err := itemFor(gcpProject, kindSession)
	if err != nil {
		return nil, err
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("the session's lock: %w", err)
	}
	dir = filepath.Join(dir, "fugaro", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("the session's lock: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(dir, item.Name()+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("the session's lock: %w", err)
	}
	free := func() { _ = filelock.Unlock(f); _ = f.Close() }
	got := make(chan error, 1)
	go func() { got <- filelock.Lock(f) }()
	ended := errors.New("another fugaro command is holding this computer's sign-in: end it, then try again")
	timer := time.NewTimer(lockWait)
	defer timer.Stop()
	select {
	case err := <-got:
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("the session's lock: %w", err)
		}
		return free, nil
	case <-timer.C:
	case <-ctx.Done():
		ended = ctx.Err()
	}
	// The wait cannot be interrupted, so the lock is given back when it comes.
	go func() {
		if <-got == nil {
			free()
		} else {
			_ = f.Close()
		}
	}()
	return nil, ended
}
