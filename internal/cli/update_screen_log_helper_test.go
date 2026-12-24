package cli

//fugaro:labels update

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// withUpdateLog is what a test of the update door reads as the run's account:
// the screen and then the log the run kept. The screen holds only the lines a
// person must read (D4448) and the log holds every line, so a test that pins an
// ordinary line reads the log through this; a test that pins what the screen
// shows or hides calls executeScreen.
// FUGARO_TEST_SCREEN_ONLY=1 makes every test read the screen alone, to find a
// line a person must read that only the log holds.
var updateScreenOnly bool

// screenOnly makes the test read what the update door shows and nothing of the
// log, for a test that counts lines on the screen or pins what it never shows.
func screenOnly(t *testing.T) {
	t.Helper()
	updateScreenOnly = true
	t.Cleanup(func() { updateScreenOnly = false })
}

func withUpdateLog(t *testing.T, args []string, before map[string]bool, out string) string {
	t.Helper()
	if len(args) == 0 || (args[0] != "update" && args[0] != "setup") || updateScreenOnly || os.Getenv("FUGARO_TEST_SCREEN_ONLY") != "" {
		return out
	}
	// These modes print a document or a plan on stdout, which is no transcript.
	for _, a := range []string{"--json", "--print-vars", "--plan-only", "--forget", "--config-only", "--repo"} {
		if slices.Contains(args, a) {
			return out
		}
	}
	dir := logDirOrEmpty()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	var b strings.Builder
	b.WriteString(out)
	for _, e := range entries {
		if before[e.Name()] || !strings.HasPrefix(e.Name(), args[0]+"-") {
			continue
		}
		if data, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil {
			b.WriteString("\n")
			b.Write(data)
		}
	}
	return b.String()
}

func logDirOrEmpty() string {
	base, err := localcfg.UserDir(os.Getenv, runtime.GOOS, localcfg.DirState)
	if err != nil {
		return ""
	}
	return filepath.Join(base, "fugaro", "logs")
}

func updateLogNames() map[string]bool {
	names := map[string]bool{}
	if entries, err := os.ReadDir(logDirOrEmpty()); err == nil {
		for _, e := range entries {
			names[e.Name()] = true
		}
	}
	return names
}

// executeScreen is executeStdin that returns the screen alone, for a test that
// pins what the update door shows or hides.
func executeScreen(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	cmd := NewRootCmd()
	var out, errOut bytes.Buffer
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(NormalizeArgs(args))
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

// screenOf is the screen part of an update's account from executeStdin: what the
// run printed, which ends on the summary block's Log line, before the log's own
// text that withUpdateLog appends.
func screenOf(out string) string {
	if i := strings.Index(out, "\nLog: "); i >= 0 {
		if j := strings.IndexByte(out[i+1:], '\n'); j >= 0 {
			return out[:i+1+j+1]
		}
	}
	return out
}
