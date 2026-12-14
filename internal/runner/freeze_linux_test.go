//go:build linux

package runner

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// startTree runs script under sh and returns its pid once the tree has had
// time to fork; the cleanup kills everything below it, stopped or not.
func startTree(t *testing.T, script string) int {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	t.Cleanup(func() {
		for p := range descendants(pid) {
			_ = syscall.Kill(p, syscall.SIGKILL)
		}
		_ = cmd.Wait()
	})
	time.Sleep(300 * time.Millisecond)
	return pid
}

func assertAllStopped(t *testing.T, pid, atLeast int) {
	t.Helper()
	d := descendants(pid)
	if len(d) < atLeast {
		t.Fatalf("found %d processes under %d, want at least %d", len(d), pid, atLeast)
	}
	for p, st := range d {
		if st != 'T' && st != 't' && st != 'Z' {
			t.Errorf("process %d is in state %c, want stopped", p, st)
		}
	}
}

func TestFreezeStopsEveryDescendant(t *testing.T) {
	pid := startTree(t, "sleep 60 & sleep 60 & wait")
	resume, err := freezeFence(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer resume()
	assertAllStopped(t, pid, 3)
}

func TestFreezeCatchesASetsidChild(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("no setsid on this machine")
	}
	pid := startTree(t, "setsid sleep 60 & wait")
	resume, err := freezeFence(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer resume()
	assertAllStopped(t, pid, 2)
}

func TestFreezeCatchesANestedPIDNamespace(t *testing.T) {
	if err := exec.Command("unshare", "-Urpf", "--mount-proc", "true").Run(); err != nil {
		t.Skipf("this kernel refuses namespaces: %v", err)
	}
	pid := startTree(t, "unshare -Urpf --mount-proc sh -c 'sleep 60 & sleep 60 & wait' & wait")
	resume, err := freezeFence(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer resume()
	assertAllStopped(t, pid, 4)
}

func TestFreezeCatchesAForkDuringTheWalk(t *testing.T) {
	pid := startTree(t, "while :; do sleep 60 & sleep 0.001; done")
	resume, err := freezeFence(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer resume()
	assertAllStopped(t, pid, 2)
	time.Sleep(100 * time.Millisecond)
	assertAllStopped(t, pid, 2)
}

func TestResumeContinuesWhatWasStopped(t *testing.T) {
	pid := startTree(t, "sleep 60 & sleep 60 & wait")
	resume, err := freezeFence(pid)
	if err != nil {
		t.Fatal(err)
	}
	resume()
	deadline := time.Now().Add(2 * time.Second)
	for {
		stopped := 0
		for _, st := range descendants(pid) {
			if st == 'T' || st == 't' {
				stopped++
			}
		}
		if stopped == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d processes are still stopped after resume", stopped)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
