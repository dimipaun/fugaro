//go:build !linux

package fence

import "errors"

// startEgress has nothing to start: a fresh network namespace is Linux's, and
// the fence only runs where unshare does.
func startEgress(string, []string, string) error {
	return errors.New("fence: network namespaces need Linux")
}
