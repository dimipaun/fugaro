//go:build !unix

package gcloudexec

import "os/exec"

// detach does nothing where there is no session to leave; no release is built
// for such a platform.
func detach(*exec.Cmd) {}
