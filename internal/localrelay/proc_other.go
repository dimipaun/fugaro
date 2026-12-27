//go:build !unix || (solaris && !illumos) || aix

package localrelay

import (
	"errors"
	"os"
	"os/exec"
)

// Local runs need Docker Desktop on macOS or Linux (D4538): no relay here.
func lock(*os.File) bool { return false }

// Hold has no lock to take where no local run is placed.
func Hold(string) (func(), error) { return nil, errors.New("local runs are not supported here") }

func held(*os.File) bool { return false }

// Detach does nothing where no local run is placed.
func Detach(*exec.Cmd) {}
