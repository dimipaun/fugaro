//go:build !windows && (aix || (solaris && !illumos) || !unix)

package filelock

import (
	"os"
	"sync"
)

// These platforms have neither call, so the lock holds within one process only.
var mu sync.Mutex

func Lock(*os.File) error { mu.Lock(); return nil }

func Unlock(*os.File) error { mu.Unlock(); return nil }
