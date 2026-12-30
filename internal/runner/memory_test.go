package runner_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const memoryReason = "The tests ran out of memory: give the workflow a larger job_shape."

// memoryFixture points the runner at a kill count of 0 and returns the shell
// line that has the kernel count one more.
func memoryFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "proc"), 0o755); err != nil {
		t.Fatal(err)
	}
	vmstat := filepath.Join(root, "proc", "vmstat")
	if err := os.WriteFile(vmstat, []byte("oom_kill 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runner.SetMemoryRoot(t, root)
	return "read -r _ n < '" + vmstat + "'; echo \"oom_kill $((n+1))\" > '" + vmstat + "'"
}

func TestMemoryKillGoesOnThenStops(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lines    func(kill string) string // what the last verify runs before the passing suite
		attempts int
		stops    bool
	}{
		{"once", func(kill string) string {
			return `if [ ! -f "$HOME/killed" ]; then : > "$HOME/killed"; ` + kill + "; exit 1; fi"
		}, 2, false},
		{"twice, with no report", func(kill string) string { return kill + "; exit 1" }, 2, true},
		{"a killed rerun", func(kill string) string {
			return `if [ ! -f "$HOME/first" ]; then : > "$HOME/first"; mkdir -p build/test-results
echo '<testsuite name="s"><testcase classname="pkg.Suite" name="alpha"><failure/></testcase></testsuite>' > build/test-results/TEST-s.xml; exit 1; fi
if [ ! -f "$HOME/killed" ]; then : > "$HOME/killed"; ` + kill + "; exit 1; fi"
		}, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := "#!/bin/sh\nfails=\"\"\ncase \"$FUGARO_VERIFY_SCOPE\" in run|retry)\n" + tc.lines(memoryFixture(t)) + "\n;; esac\n" + flakeSuite
			h := flakeHarness(t, flakeCfg(t, "", true), script)
			rec, err := h.run(t, implement("feature"), review("ship", 0))
			if err != nil {
				t.Fatal(err)
			}
			if n := len(flakeTestRecords(t, h)); n != tc.attempts+1 {
				t.Errorf("%d test records, want the agent's and %d of the last verify", n, tc.attempts)
			}
			if !tc.stops {
				if rec.Outcome != runstore.OutcomeReady {
					t.Fatalf("outcome %s (%s), want ready", rec.Outcome, rec.Reason)
				}
				return
			}
			if rec.FailureClass != failure.Environment || rec.Reason != memoryReason {
				t.Fatalf("class %s, reason %q", rec.FailureClass, rec.Reason)
			}
		})
	}
}

// A last verify that timed out, whose second attempt memory killed, is run
// again whole: only the second kill of a run ends it (R3).
func TestMemoryKillAfterATimeout(t *testing.T) {
	kill := memoryFixture(t)
	script := flakeHangScript("sleep 60", `if [ ! -f "$HOME/killed" ]; then : > "$HOME/killed"; `+kill+"; exit 1; fi")
	h := flakeHarness(t, flakeCfg(t, "3s", true), script)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(runScopeTestRecords(flakeTestRecords(t, h))); n != 3 || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("%d whole attempts, outcome %s (%s), want 3 and ready", n, rec.Outcome, rec.Reason)
	}
}

func TestMemoryKillInTheGateIsTold(t *testing.T) {
	cfg := gateCfg(t, "test-and-fix", 1, memoryFixture(t)+"; exit 1", "", "")
	h := newHarnessFiles(t, cfg, nil, gateFiles("test-and-fix", testAndFixRecipe))
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if len(h.agent.calls) == 0 || !strings.Contains(h.agent.calls[0].Prompt, "The check gate's tests ran out of memory.") {
		t.Fatalf("calls = %+v, want the implement prompt to name the memory kill", h.agent.calls)
	}
}

func TestGateFailureWithNoMemoryKillIsNotToldOfOne(t *testing.T) {
	memoryFixture(t)
	h := newHarnessFiles(t, gateCfg(t, "test-and-fix", 1, "exit 1", "", ""), nil, gateFiles("test-and-fix", testAndFixRecipe))
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if len(h.agent.calls) == 0 {
		t.Fatal("no stage ran")
	}
	prompt := h.agent.calls[0].Prompt
	if !strings.HasPrefix(prompt, "Add a feature\n\n") || !strings.Contains(prompt, "The check gate ran before you started and found a failure: ") {
		t.Fatalf("prompt = %q, want the implement prompt after a failed check gate", prompt)
	}
	if strings.Contains(prompt, "ran out of memory") {
		t.Fatalf("prompt = %q, want no memory kill named", prompt)
	}
}

func TestMemoryKillInARebase(t *testing.T) {
	kill := memoryFixture(t)
	_, rec, _ := rebasedRecord(t, map[string]string{"test.sh": kill + "\nexit 1\n"}, resolveTheConflict)
	if rec.FailureClass != failure.Environment || rec.Reason != memoryReason || rec.PushedHead != "" {
		t.Fatalf("rec = %+v, want the memory stop and nothing pushed", rec)
	}
}

// memoryPeakFixture points the runner at a peak of 1 GiB (none when unread) and
// returns the shell line that raises it to 2 GiB.
func memoryPeakFixture(t *testing.T, unread bool) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "sys", "fs", "cgroup", "memory")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	peak := filepath.Join(dir, "memory.max_usage_in_bytes")
	if !unread {
		if err := os.WriteFile(peak, []byte("1073741824\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runner.SetMemoryRoot(t, root)
	if unread {
		return ":"
	}
	return "echo 2147483648 > '" + peak + "'"
}

// peakRun is a whole run whose last verify raises the peak.
func peakRun(t *testing.T, unread bool) (*harness, *runstore.Record) {
	t.Helper()
	script := "#!/bin/sh\nfails=\"\"\ncase \"$FUGARO_VERIFY_SCOPE\" in run) " + memoryPeakFixture(t, unread) + ";; esac\n" + flakeSuite
	h := flakeHarness(t, flakeCfg(t, "", true), script)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	return h, rec
}

func TestStagePeakMemory(t *testing.T) {
	_, rec := peakRun(t, false)
	if len(rec.Stages) < 2 {
		t.Fatalf("stages = %+v", rec.Stages)
	}
	for i, s := range rec.Stages {
		want := int64(1 << 30)
		if i == len(rec.Stages)-1 {
			want = 2 << 30 // the last verify's own peak
		}
		if s.PeakMemoryBytes == nil || *s.PeakMemoryBytes != want {
			t.Errorf("%s peak = %v, want %d", s.Name, s.PeakMemoryBytes, want)
		}
	}
	_, rec = peakRun(t, true)
	for _, s := range rec.Stages {
		if s.PeakMemoryBytes != nil {
			t.Errorf("%s peak = %d with nothing to read", s.Name, *s.PeakMemoryBytes)
		}
	}
}

func TestStatusSectionPrintsPeakMemory(t *testing.T) {
	h, _ := peakRun(t, false)
	prs := h.provider.Snapshot().PRs
	if len(prs) != 1 || !strings.Contains(prs[0].Body, "peak memory 2.0 GiB") {
		t.Fatalf("PRs = %+v", prs)
	}
	limit, peak := int64(8<<30), int64(3<<29)
	got := runner.PeakMemoryText([]runstore.StageTiming{{PeakMemoryBytes: &peak}, {}}, &limit)
	if got != "peak memory 1.5 GiB of 8.0 GiB" {
		t.Errorf("text = %q", got)
	}
}
