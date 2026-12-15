//go:build linux

package runner

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const freezeBound = 5 * time.Second

// errFreezeNotHeld is what resume returns when the agent's processes moved
// while frozen (a self-armed SIGCONT, a new process): the verify run under
// the freeze is kept as unclean.
var errFreezeNotHeld = errors.New("the agent's processes ran during the freeze")

// freezeFence stops pid and every process below it, walked from the runner's
// own /proc so a setsid child or a nested PID namespace is still found. A
// scan that finds nothing left running ends it; one pass would lose to a fork
// race or a process that sends SIGCONT. SIGSTOP cannot stop a process from
// resuming itself later, so the settled state is recorded and resume checks
// it again: a stopped thread is never switched out, so any change means the
// freeze did not hold. resume always continues everything it stopped.
func freezeFence(pid int) (resume func() error, err error) {
	stopped := map[int]bool{}
	cont := func() {
		for p := range stopped {
			_ = syscall.Kill(p, syscall.SIGCONT)
		}
	}
	deadline := time.Now().Add(freezeBound)
	for {
		procs, err := descendants(pid)
		if err != nil {
			cont()
			return nil, err
		}
		running := 0
		for p, state := range procs {
			if state == 'T' {
				continue
			}
			running++
			if err := syscall.Kill(p, syscall.SIGSTOP); err == nil {
				stopped[p] = true
			}
		}
		if running == 0 {
			break
		}
		if time.Now().After(deadline) {
			cont()
			return nil, fmt.Errorf("the agent's processes did not stop within %s", freezeBound)
		}
		time.Sleep(time.Millisecond)
	}
	before, err := snapshot(pid)
	if err == nil && anyRunning(before) {
		err = errors.New("the agent's processes were running after the freeze settled")
	}
	if err != nil {
		cont()
		return nil, err
	}
	return func() error {
		after, err := snapshot(pid)
		cont()
		if err != nil || anyRunning(after) || !slices.Equal(before, after) {
			return errFreezeNotHeld
		}
		return nil
	}, nil
}

// anyRunning reports a thread whose state is not stopped or a zombie. A
// thread that resumed itself and is still on a CPU has not been switched
// out, so its counts alone would not show it.
func anyRunning(lines []string) bool {
	for _, l := range lines {
		if st := strings.Fields(l)[2]; st != "T" && st != "t" && st != "Z" {
			return true
		}
	}
	return false
}

// snapshot lists the frozen tree as sorted "pid tid state voluntary
// nonvoluntary" lines: the process set, the thread set, each thread's state
// and its context-switch counts. A status that cannot be read, or that lacks
// a counter, is an error: the check never passes on what it could not see.
func snapshot(root int) ([]string, error) {
	procs, err := descendants(root)
	if err != nil {
		return nil, err
	}
	var out []string
	for p := range procs {
		tasks, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", p))
		if err != nil {
			return nil, err
		}
		for _, t := range tasks {
			b, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%s/status", p, t.Name()))
			if err != nil {
				return nil, err
			}
			var st, v, nv string
			for _, l := range strings.Split(string(b), "\n") {
				if s, ok := strings.CutPrefix(l, "State:"); ok {
					st, _, _ = strings.Cut(strings.TrimSpace(s), " ")
				}
				if s, ok := strings.CutPrefix(l, "voluntary_ctxt_switches:"); ok {
					v = strings.TrimSpace(s)
				}
				if s, ok := strings.CutPrefix(l, "nonvoluntary_ctxt_switches:"); ok {
					nv = strings.TrimSpace(s)
				}
			}
			if st == "" || v == "" || nv == "" {
				return nil, fmt.Errorf("/proc/%d/task/%s/status lacks its state or switch counts", p, t.Name())
			}
			out = append(out, fmt.Sprintf("%d %s %s %s %s", p, t.Name(), st, v, nv))
		}
	}
	slices.Sort(out)
	return out, nil
}

// statFields returns the fields of a /proc stat file after the last ")": comm
// is parenthesised and may hold spaces.
func statFields(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	s := string(b)
	return strings.Fields(s[strings.LastIndex(s, ")")+1:])
}

// descendants maps root and each process below it to 'T' when every thread is
// stopped (or a zombie) and 'R' otherwise. A process whose main thread is a
// zombie while other threads run is running. It fails when /proc cannot be
// read or root is not in it, so an empty walk never reads as a frozen tree.
func descendants(root int) (map[int]byte, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("reading /proc: %w", err)
	}
	state := map[int]byte{}
	children := map[int][]int{}
	for _, e := range entries {
		p, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		f := statFields("/proc/" + e.Name() + "/stat")
		if len(f) < 2 {
			continue
		}
		ppid, err := strconv.Atoi(f[1])
		if err != nil {
			continue
		}
		st := byte('T')
		tasks, _ := os.ReadDir("/proc/" + e.Name() + "/task")
		for _, t := range tasks {
			tf := statFields("/proc/" + e.Name() + "/task/" + t.Name() + "/stat")
			if len(tf) > 0 && tf[0] != "T" && tf[0] != "t" && tf[0] != "Z" {
				st = 'R'
			}
		}
		state[p] = st
		children[ppid] = append(children[ppid], p)
	}
	if _, ok := state[root]; !ok {
		return nil, fmt.Errorf("process %d is not in /proc", root)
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
	return out, nil
}
