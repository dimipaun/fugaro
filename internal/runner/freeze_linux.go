//go:build linux

package runner

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const freezeBound = 5 * time.Second

// freezeFence stops pid and every process below it, walked from the runner's
// own /proc so a setsid child or a nested PID namespace is still found. A
// scan that finds nothing left running ends it; one pass would lose to a fork
// race or a process that sends SIGCONT.
func freezeFence(pid int) (func(), error) {
	stopped := map[int]bool{}
	resume := func() {
		for p := range stopped {
			_ = syscall.Kill(p, syscall.SIGCONT)
		}
	}
	deadline := time.Now().Add(freezeBound)
	for {
		running := 0
		for p, state := range descendants(pid) {
			if state == 'T' || state == 't' || state == 'Z' {
				continue
			}
			running++
			if err := syscall.Kill(p, syscall.SIGSTOP); err == nil {
				stopped[p] = true
			}
		}
		if running == 0 {
			return resume, nil
		}
		if time.Now().After(deadline) {
			resume()
			return nil, fmt.Errorf("the agent's processes did not stop within %s", freezeBound)
		}
		time.Sleep(time.Millisecond)
	}
}

// descendants maps pid and each process below it to its state letter.
func descendants(root int) map[int]byte {
	entries, _ := os.ReadDir("/proc")
	state := map[int]byte{}
	children := map[int][]int{}
	for _, e := range entries {
		p, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		// comm is parenthesised and may hold spaces: the fields start after the last ")".
		s := string(b)
		f := strings.Fields(s[strings.LastIndex(s, ")")+1:])
		if len(f) < 2 {
			continue
		}
		ppid, err := strconv.Atoi(f[1])
		if err != nil {
			continue
		}
		state[p] = f[0][0]
		children[ppid] = append(children[ppid], p)
	}
	out := map[int]byte{}
	var walk func(int)
	walk = func(p int) {
		st, ok := state[p]
		if !ok || out[p] != 0 {
			return
		}
		out[p] = st
		for _, c := range children[p] {
			walk(c)
		}
	}
	walk(root)
	return out
}
