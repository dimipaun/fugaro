//go:build !unix || (solaris && !illumos) || aix

package localrelay

import (
	"os"
	"os/exec"
)

// Local runs need Docker Desktop on macOS or Linux (D4538): no relay here.
func lock(*os.File) bool { return false }

func held(*os.File) bool { return false }

func detach(*exec.Cmd) {}
