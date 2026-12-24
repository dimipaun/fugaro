//go:build linux

package runner

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// The helper processes below are this test binary re-run with the variable
// set; init runs on the process's main thread, which is what both need.
const freezeHelperEnv = "FUGARO_FREEZE_HELPER"

func init() {
	switch os.Getenv(freezeHelperEnv) {
	case "selfcont":
		runtime.LockOSThread()
		go func() {
			for {
				_ = syscall.Getpid()
			}
		}()
		// One-shot timers that deliver SIGCONT to the process: a stopped
		// process resumes itself, which SIGSTOP alone cannot prevent.
		var clock [1]int
		for i := 0; i < 100; i++ {
			var timer int32
			ev := [64]byte{}
			*(*int32)(unsafe.Pointer(&ev[8])) = int32(syscall.SIGCONT)
			*(*int32)(unsafe.Pointer(&ev[12])) = 0 // SIGEV_SIGNAL
			if _, _, e := syscall.Syscall(syscall.SYS_TIMER_CREATE, uintptr(clock[0]), uintptr(unsafe.Pointer(&ev[0])), uintptr(unsafe.Pointer(&timer))); e != 0 {
				fmt.Println("timer_create:", e)
				os.Exit(1)
			}
			d := 400*time.Millisecond + time.Duration(i)*10*time.Millisecond
			spec := [4]int64{0, 0, int64(d / time.Second), int64(d % time.Second)}
			if _, _, e := syscall.Syscall6(syscall.SYS_TIMER_SETTIME, uintptr(timer), 0, uintptr(unsafe.Pointer(&spec[0])), 0, 0, 0); e != 0 {
				fmt.Println("timer_settime:", e)
				os.Exit(1)
			}
		}
		fmt.Println("ready")
		select {}
	case "zombieleader":
		runtime.LockOSThread()
		go func() {
			for {
				_ = syscall.Getpid()
			}
		}()
		time.Sleep(100 * time.Millisecond)
		fmt.Println("ready")
		// exit, not exit_group: the main thread ends and the others run on.
		syscall.RawSyscall(syscall.SYS_EXIT, 0, 0, 0)
	}
}

// startHelper runs this binary as the named helper and returns its pid once it
// reports ready.
func startHelper(t *testing.T, name string) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), freezeHelperEnv+"="+name)
	return startReady(t, cmd, name)
}

// startReady starts cmd and returns its pid once it prints "ready".
func startReady(t *testing.T, cmd *exec.Cmd, name string) int {
	t.Helper()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	t.Cleanup(func() {
		_ = syscall.Kill(pid, syscall.SIGCONT)
		_ = syscall.Kill(pid, syscall.SIGKILL)
		_ = cmd.Wait()
	})
	line, _ := bufio.NewReader(out).ReadString('\n')
	if strings.TrimSpace(line) != "ready" {
		t.Fatalf("helper %s said %q, want ready", name, line)
	}
	return pid
}

// threadStates reads every thread's state straight from /proc, apart from
// the code under test.
func threadStates(t *testing.T, pid int) string {
	t.Helper()
	tasks, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid))
	if err != nil {
		t.Fatal(err)
	}
	var states strings.Builder
	for _, task := range tasks {
		f := statFields(fmt.Sprintf("/proc/%d/task/%s/stat", pid, task.Name()))
		if len(f) > 0 {
			states.WriteString(f[0])
		}
	}
	return states.String()
}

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
		procs, _ := descendants(pid)
		for p := range procs {
			_ = syscall.Kill(p, syscall.SIGKILL)
		}
		_ = cmd.Wait()
	})
	time.Sleep(300 * time.Millisecond)
	return pid
}

func assertAllStopped(t *testing.T, pid, atLeast int) {
	t.Helper()
	d, err := descendants(pid)
	if err != nil {
		t.Fatal(err)
	}
	if len(d) < atLeast {
		t.Fatalf("found %d processes under %d, want at least %d", len(d), pid, atLeast)
	}
	for p, st := range d {
		if st != 'T' {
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
	assertAllStopped(t, pid, 3)
	if err := resume(); err != nil {
		t.Errorf("a held freeze reported %v", err)
	}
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
		procs, err := descendants(pid)
		if err != nil {
			t.Fatal(err)
		}
		for _, st := range procs {
			if st == 'T' {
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

func TestFreezeReportsAChildThatResumesItself(t *testing.T) {
	pid := startHelper(t, "selfcont")
	resume, err := freezeFence(pid)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(700 * time.Millisecond)
	if err := resume(); !errors.Is(err, errFreezeNotHeld) {
		t.Fatalf("resume = %v, want errFreezeNotHeld", err)
	}
}

func TestFreezeStopsAProcessWhoseMainThreadExited(t *testing.T) {
	pid := startHelper(t, "zombieleader")
	time.Sleep(200 * time.Millisecond)
	if got := threadStates(t, pid); !strings.Contains(got, "Z") {
		t.Skipf("the main thread did not become a zombie here: %q", got)
	}
	resume, err := freezeFence(pid)
	if err != nil {
		t.Fatal(err)
	}
	defer resume()
	if got := threadStates(t, pid); strings.Trim(got, "TtZ") != "" {
		t.Errorf("thread states after the freeze = %q, want every thread stopped", got)
	}
}

func TestFreezeFailsWhenTheRootIsGone(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := descendants(cmd.Process.Pid); err == nil {
		t.Error("descendants of a gone pid returned no error")
	}
	if _, err := freezeFence(cmd.Process.Pid); err == nil {
		t.Error("freezeFence of a gone pid returned no error")
	}
}

// A single-threaded process that was continued and then spins is on a CPU and
// never switched out, so the counts alone stay put. The Go runtime's own threads
// would move them, hence perl. The SIGCONT is sent from here, after the freeze:
// a timer armed by the child can fire before a slow freeze and change nothing.
func TestFreezeReportsAThreadThatResumedAndIsStillOnACPU(t *testing.T) {
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("no perl on this machine")
	}
	pid := startReady(t, exec.Command(perl, "-e", `$|=1; print "ready\n"; while(1){}`), "perl spinner")
	resume, err := freezeFence(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); threadStates(t, pid) != "R"; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("thread states after SIGCONT = %q, want R", threadStates(t, pid))
		}
	}
	if err := resume(); !errors.Is(err, errFreezeNotHeld) {
		t.Fatalf("resume = %v, want errFreezeNotHeld", err)
	}
}
