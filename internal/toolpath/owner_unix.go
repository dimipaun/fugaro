//go:build unix

package toolpath

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

func owner(path string) (uint32, fs.FileMode, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, errors.New("no owner for " + path)
	}
	return st.Uid, info.Mode(), nil
}
