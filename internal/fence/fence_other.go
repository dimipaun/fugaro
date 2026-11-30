//go:build !linux

package fence

import "errors"

// loopbackUp has nothing to bring up: a fresh network namespace is Linux's, and the
// fence only runs where unshare does.
func loopbackUp() error { return errors.New("fence: network namespaces need Linux") }
