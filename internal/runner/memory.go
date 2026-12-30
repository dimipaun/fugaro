package runner

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// memoryRoot prefixes the kernel's files; tests point it at fixtures.
var memoryRoot = ""

// readMemory reads the kernel's count of memory kills and the job's peak use,
// from the sources Check 1810 saw move in a real job (cgroup v2's
// memory.events and memory.peak are unreadable there). ok is false when no
// kill count could be read; peak is 0 when unread.
func readMemory() (kills int64, peak uint64, ok bool) {
	for _, path := range []string{"/proc/vmstat", "/sys/fs/cgroup/memory/memory.oom_control"} {
		data, err := os.ReadFile(memoryRoot + path)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			if f := strings.Fields(line); len(f) == 2 && f[0] == "oom_kill" {
				if n, err := strconv.ParseInt(f[1], 10, 64); err == nil {
					kills, ok = max(kills, n), true
				}
			}
		}
	}
	if data, err := os.ReadFile(memoryRoot + "/sys/fs/cgroup/memory/memory.max_usage_in_bytes"); err == nil {
		peak, _ = strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	}
	return kills, peak, ok
}

// peakMemory is the job's peak use so far, nil when unread.
func peakMemory() *int64 {
	_, peak, _ := readMemory()
	if peak == 0 {
		return nil
	}
	n := int64(peak)
	return &n
}

// notePeakMemory raises the last stage's peak after a verify of the runner's
// own, which has no row. Only the run's own goroutine may call it.
func (r *run) notePeakMemory() {
	if r.rec == nil || len(r.rec.Stages) == 0 {
		return
	}
	if p := peakMemory(); p != nil {
		r.rec.Stages[len(r.rec.Stages)-1].PeakMemoryBytes = p
	}
}

// memoryLimit is the memory of the run's job shape, nil when the run has
// none or the policy cannot say.
func (r *run) memoryLimit(ctx context.Context) *int64 {
	if r.job.Profile == "" {
		return nil
	}
	p, _, err := r.projectPolicy(ctx)
	if err != nil || p == nil {
		return nil
	}
	cur, err := p.JobShapeFor(r.job.Profile)
	if err != nil {
		return nil
	}
	gib, err := backend.MemoryGiB(cur.Memory)
	if err != nil {
		return nil
	}
	n := int64(gib * (1 << 30))
	return &n
}

// PeakMemoryText is the line the status section and diagnose print: the highest
// peak of the stages, beside the limit when there is one. "" with no peak.
func PeakMemoryText(stages []runstore.StageTiming, limit *int64) string {
	peak := int64(0)
	for _, s := range stages {
		if s.PeakMemoryBytes != nil {
			peak = max(peak, *s.PeakMemoryBytes)
		}
	}
	if peak <= 0 {
		return ""
	}
	gib := func(n int64) string { return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30)) }
	s := "peak memory " + gib(peak)
	if limit != nil {
		s += " of " + gib(*limit)
	}
	return s
}

// watchMemory is called before a verify; what it returns judges the record.
// A kill counts when a test verify failed, memory killed a process while it
// ran and no test failed by its own name. The second in a run stops it, and
// so does the first when once says no other attempt follows.
func (r *run) watchMemory() func(ctx context.Context, rec verify.Record, once bool) (counted, stopped bool) {
	before, _, okBefore := readMemory()
	return func(ctx context.Context, rec verify.Record, once bool) (bool, bool) {
		after, _, ok := readMemory()
		if !okBefore || !ok || after <= before || rec.Kind != verify.KindTest || rec.Good() || rec.OwnFailure {
			return false, false
		}
		r.mu.Lock()
		r.memoryKills++
		n := r.memoryKills
		r.mu.Unlock()
		r.d.Log.Warn("memory killed a process while the tests ran", "kills", n)
		if n < 2 && !once {
			return true, false
		}
		return true, r.stopForEnvironment(r.memoryReason(ctx))
	}
}

// countedKills is how many verifies of this run memory has killed under.
func (r *run) countedKills() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.memoryKills
}

// memoryReason names the size of the job's job shape and the smallest job shape
// with more memory. A run on no profile job, or whose policy cannot say, names
// no size.
func (r *run) memoryReason(ctx context.Context) string {
	size, larger := "", ""
	if p, _, err := r.projectPolicy(ctx); err == nil && p != nil && r.job.Profile != "" {
		if cur, err := p.JobShapeFor(r.job.Profile); err == nil {
			if have, err := backend.MemoryGiB(cur.Memory); err == nil {
				size = fmt.Sprintf(" (%s, job shape %s)", cur.Memory, r.job.Profile)
				least := 0.0
				for _, name := range p.JobShapeNames() {
					m, err := backend.MemoryGiB(p.JobShapes[name].Memory)
					if err == nil && m > have && (least == 0 || m < least) {
						least, larger = m, name
					}
				}
			}
		}
	}
	line := func() string {
		s := "The tests ran out of memory" + size + ": give the workflow a larger job_shape"
		if larger != "" {
			s += ", such as " + larger
		}
		return pluginwire.PrintableN(r.redact(s+"."), 400)
	}
	// Two 40-character job shape names do not fit: drop the suggestion, not its end.
	if len(line()) > noDockerReasonRunes {
		larger = ""
	}
	return clipRunes(line(), noDockerReasonRunes)
}
