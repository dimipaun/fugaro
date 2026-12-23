//go:build !unix

package toolpath

import (
	"errors"
	"io/fs"
)

// Never reached in a job: the check is on only in a job image, which is Linux.
func owner(string) (uint32, fs.FileMode, error) {
	return 0, 0, errors.New("no file owners on this platform")
}
