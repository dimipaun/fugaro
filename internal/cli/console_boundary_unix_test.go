//go:build !windows

package cli

//fugaro:labels unplaced

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestConsoleBoundaryWalkRefusesAFIFO is the half of the walk's non-regular
// refusal that needs a unix call to set up, and it is the half that keeps the
// scan from hanging.
//
// The read is what the walk would otherwise do: os.ReadFile on a FIFO blocks
// until a writer opens it, and none ever does, so an install tree under the
// console directory that held a FIFO named *.go hung this scan instead of
// failing it -- past the package's timeout, with nothing but a goroutine dump
// to say why. The walk refuses the entry by name, and this call returning at
// all is the assertion that it did not block. The tree is a t.TempDir(); the
// repository is never written to.
func TestConsoleBoundaryWalkRefusesAFIFO(t *testing.T) {
	root := t.TempDir()
	fifo := filepath.Join(root, consoleDirName, "node_modules", "dep", "probe.go")
	if err := os.MkdirAll(filepath.Dir(fifo), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := consoleBoundaryWalk(root, nil)
	if err == nil {
		t.Error("the walk read a FIFO named *.go: opening one is a read that may never return, so it must be refused rather than opened")
	} else if !strings.Contains(err.Error(), filepath.ToSlash(filepath.Join(consoleDirName, "node_modules", "dep", "probe.go"))) {
		t.Errorf("the walk refused a FIFO named *.go without naming it: %v", err)
	}
}
