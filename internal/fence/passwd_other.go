//go:build !linux

package fence

// bindPasswdHome has nothing to bind: the fence only runs where unshare does.
func bindPasswdHome(string, int) error { return nil }
