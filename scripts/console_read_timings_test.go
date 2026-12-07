package scripts_test

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestConsoleReadTimingsScript runs scripts/console-read-timings_test.sh, the
// hermetic half of Check 711. Its cases run the owner-run script's own
// `--self-test` against a stub `fugaro` (the script's ranking and read-only
// assertions) and against copies of this checkout's SPAWN_COMMANDS table in a
// temporary directory, so the two drift directions are exercised here rather
// than at the owner's terminal: a table row the script's lists do not name and
// a list name the table has lost both stop the pass, naming the row. Nothing
// here reads an installation or spawns the CLI.
func TestConsoleReadTimingsScript(t *testing.T) {
	for _, tool := range []string{"bash", "mktemp", "python3", "perl", "awk", "sort", "wc", "head", "cut", "tr", "sleep"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	cmd := exec.Command("bash", filepath.Join(testutil.ModuleRoot(), "scripts", "console-read-timings_test.sh"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("console-read-timings_test.sh: %v\n%s", err, out)
	}
}
