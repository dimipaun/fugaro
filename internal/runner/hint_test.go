package runner

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// hintRun is an isolated run whose last verify failed with tail, so a test can
// ask what hint logTail gives it. entry is the job's catalog entry (R7), and
// list is the egress list the run holds, nil for a run whose entry declares
// none.
func hintRun(t *testing.T, tail string, job jobTriple, list []string, env []string) *run {
	t.Helper()
	r := &run{
		d: Deps{
			StateDir: t.TempDir(),
			Log:      slog.New(slog.DiscardHandler),
			Env:      env,
		},
		job:        job,
		egressList: list,
	}
	writeVerifyTail(t, r.d.StateDir, 1, tail)
	return r
}

// writeVerifyTail writes the stored output of verify record n, which is what
// logTail reads through verify.LogTail.
func writeVerifyTail(t *testing.T, stateDir string, n int, tail string) {
	t.Helper()
	dir := filepath.Join(stateDir, "verify-logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%04d.log", n)), []byte(tail), 0o644); err != nil {
		t.Fatal(err)
	}
}

// failedTestRecord is the one failed verify record a hint test points logTail
// at; its output is the file hintRun wrote.
func failedTestRecord() []verify.Record {
	return []verify.Record{{N: 1, Kind: verify.KindTest, Passed: false}}
}

// hintedTail runs logTail over failedTestRecord and fails the test when it
// returned no tail.
func hintedTail(t *testing.T, r *run) *LogTail {
	t.Helper()
	tail := r.logTail(false, failedTestRecord())
	if tail == nil {
		t.Fatal("logTail returned no tail for a failed verify record that left output")
	}
	return tail
}

// TestNoNetworkHintOnResolveFailure: a fenced verify that could not resolve a
// name, on a job whose entry declares no egress list, carries the hint naming
// the catalog egress key — and the run logs that line once, however many
// report sites ask for the tail (R6, H1).
func TestNoNetworkHintOnResolveFailure(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	cap := &captureLog{}
	r := hintRun(t, "error sending request: dns error: Temporary failure in name resolution",
		jobTriple{Profile: "standard", Entry: "api"}, nil, nil)
	r.d.Log = slog.New(cap)

	tail := hintedTail(t, r)
	if tail.Hint != hintNoList {
		t.Fatalf("hint = %q, want %q", tail.Hint, hintNoList)
	}
	// A second call, as a follow-up's report site makes, must not log it again.
	hintedTail(t, r)
	if n := countLog(cap.messages(), hintNoList); n != 1 {
		t.Fatalf("the hint was logged %d times, want 1: %v", n, cap.messages())
	}
}

// TestNoNetworkHintWithoutAnEntry: a job with no catalog entry has nowhere to
// declare a registry, so the hint says so rather than naming a key the job
// cannot carry (R6, R7).
func TestNoNetworkHintWithoutAnEntry(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r := hintRun(t, "Could not resolve host: registry.test",
		jobTriple{Profile: "standard", Provider: "github", Account: "acct"}, nil, nil)

	if tail := hintedTail(t, r); tail.Hint != hintNoEntry {
		t.Fatalf("hint = %q, want %q", tail.Hint, hintNoEntry)
	}
}

// TestNoNetworkHintWithAList: an entry that declares a list is reachable, so a
// resolve failure means the failing host is missing from it (R6).
func TestNoNetworkHintWithAList(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r := hintRun(t, "Could not resolve host: other.test",
		jobTriple{Profile: "standard", Entry: "api"}, []string{"nexus.test"}, nil)

	if tail := hintedTail(t, r); tail.Hint != hintWithList {
		t.Fatalf("hint = %q, want %q", tail.Hint, hintWithList)
	}
}

// TestNoNetworkHintOnAnAddressRefusal: when a host already on the list was
// refused because an address it resolved to is blocked, adding the host again
// would not help, so the hint says to point it at a routable address (D4065).
func TestNoNetworkHintOnAnAddressRefusal(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r := hintRun(t, "Network is unreachable",
		jobTriple{Profile: "standard", Entry: "api"}, []string{"nexus.test"}, nil)
	// The run's listener records the refusal the way E4's handle does.
	e := &egress{}
	e.markListedRefused()
	r.egress = e

	if tail := hintedTail(t, r); tail.Hint != hintAddressRefused {
		t.Fatalf("hint = %q, want %q", tail.Hint, hintAddressRefused)
	}
}

// TestNoHintOnARegistry401: a 401 prints "Could not transfer artifact", which
// is not a name-resolution or connection failure, so the tail carries no hint
// (R6).
func TestNoHintOnARegistry401(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r := hintRun(t, "Could not transfer artifact com.example:app:jar:1.0: Could not transfer artifact: status code 401",
		jobTriple{Profile: "standard", Entry: "api"}, nil, nil)

	if tail := hintedTail(t, r); tail.Hint != "" {
		t.Fatalf("hint = %q, want none for a registry 401", tail.Hint)
	}
}

// TestNoHintOnOrdinaryFailure: a tail that looks like no network only because
// nothing in it does carries no hint.
func TestNoHintOnOrdinaryFailure(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r := hintRun(t, "--- FAIL: TestThing\n    thing_test.go:12: want 2, got 3",
		jobTriple{Profile: "standard", Entry: "api"}, nil, nil)

	if tail := hintedTail(t, r); tail.Hint != "" {
		t.Fatalf("hint = %q, want none for an ordinary failure", tail.Hint)
	}
}

// TestNoHintInALocalRun: a local run has no fence, so its commands keep the
// network and a resolve failure is never the fence's doing (A4).
func TestNoHintInALocalRun(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r := hintRun(t, "Temporary failure in name resolution",
		jobTriple{Profile: "standard", Entry: "api"}, nil, nil)
	r.d.Local = true

	if tail := hintedTail(t, r); tail.Hint != "" {
		t.Fatalf("hint = %q, want none in a local run", tail.Hint)
	}
}

// TestHintRenderedBeforeTheTail: the report shows the hint as one line above
// the tail's code block (F15).
func TestHintRenderedBeforeTheTail(t *testing.T) {
	rec := &runstore.Record{RunID: "20261213-000000-abcd", Outcome: runstore.OutcomeDraft, Reason: "tests failing on the final commit"}
	tail := &LogTail{
		Source: "fugaro verify test #2",
		Lines:  []string{"Temporary failure in name resolution"},
		Hint:   hintNoList,
	}
	report := Report(rec, "loc/", tail)

	at := strings.Index(report, hintNoList)
	if at < 0 {
		t.Fatalf("report lacks the hint %q:\n%s", hintNoList, report)
	}
	block := strings.Index(report, "```")
	if block < 0 || at > block {
		t.Fatalf("the hint is not before the tail's code block:\n%s", report)
	}
}

// countLog counts how many of msgs equal want.
func countLog(msgs []string, want string) int {
	n := 0
	for _, m := range msgs {
		if m == want {
			n++
		}
	}
	return n
}
