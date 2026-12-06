package scripts_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// todoChecklist is the fixture docs/gcp-live-checklist.md's shape, holding one
// section per class scripts/live-checks/todo.sh decides, and the two cases the
// classification exists for: a heading whose words say NOT RUN above a later
// dated pass (which is a pass, because a heading is not a record), and a section
// with no record at all.
const todoChecklist = `# Fixture checklist

## Check 1: a recorded pass (run by you; RUN 2026-01-01: PASS)

**RUN 2026-01-01 (owner): PASSES in full, exit 0.**

## Check 2: a stale heading (run by you; NOT RUN)

**RUN 2026-02-02 (owner): PASSES in full, exit 0.**

## Check 3: a recorded failure (run by you; RUN 2026-01-01: FAIL)

**RUN 2026-01-01 (owner): FAILED at step 2.**

## Check 4: a pass still owing a row (run by you; RUN 2026-01-01: PASS)

**Result, 2026-01-01 (the owner): exit 0, every measured row PASS** (the
converged run was NOT MEASURED, so it still needs an installation of yours).

## Check 5: no record at all (run by you; NOT RUN)

Written but never run.

## Check 410: an owed check whose script is named (run by you; NOT RUN)

**The commands.**

` + "```sh" + `
bash scripts/live-checks/check-410.sh --dry-run
bash scripts/live-checks/check-410.sh
` + "```" + `

## Check 6: an older failure under a later pass (run by you; RUN 2026-01-01: FAIL (a defect); RUN 2026-03-03: PASS in full)

**RUN 2026-03-03 (owner): PASSES in full, exit 0.**

## Check 7: an older pass under a later failure (run by you; RUN 2026-01-01: PASS; RUN 2026-03-03: FAIL)

**RUN 2026-03-03 (owner): FAILED at step 2.**
`

type todoRow struct {
	Check   string `json:"check"`
	Class   string `json:"class"`
	Script  string `json:"script"`
	Command string `json:"command"`
}

// runTodo runs scripts/live-checks/todo.sh over the fixture and returns its
// stdout. LIVE_CHECK_CHECKLIST is how the script is pointed at the fixture: it
// reads no file of the tree and reaches no network.
func runTodo(t *testing.T, fixture string, args ...string) string {
	t.Helper()
	script := filepath.Join(testutil.ModuleRoot(), "scripts", "live-checks", "todo.sh")
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(), "LIVE_CHECK_CHECKLIST="+fixture)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("todo.sh failed: %v\n%s", err, out)
	}
	return string(out)
}

func writeTodoFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "checklist.md")
	if err := os.WriteFile(path, []byte(todoChecklist), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLiveChecksTodoJSON pins the four classes, the stale heading and the empty
// section: only NOT RUN, FAILED and PARTIAL come back, one row each.
func TestLiveChecksTodoJSON(t *testing.T) {
	out := runTodo(t, writeTodoFixture(t), "--json")
	var rows []todoRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("todo.sh --json did not print JSON: %v\n%s", err, out)
	}
	// 1, 2 and 6 have a recorded pass and are not rows at all: the point of the
	// list is the checks still owed.
	want := []todoRow{
		{Check: "3", Class: "FAILED"},
		{Check: "4", Class: "PARTIAL"},
		{Check: "5", Class: "NOT RUN"},
		{Check: "410", Class: "NOT RUN", Script: "scripts/live-checks/check-410.sh", Command: "bash scripts/live-checks/check-410.sh"},
		{Check: "7", Class: "FAILED"},
	}
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d: %s", len(rows), len(want), out)
	}
	for i, w := range want {
		if rows[i] != w {
			t.Errorf("row %d is %+v, want %+v", i, rows[i], w)
		}
	}
}

// TestLiveChecksTodoText pins the same rows as the text list, which is what the
// owner is handed.
func TestLiveChecksTodoText(t *testing.T) {
	out := runTodo(t, writeTodoFixture(t))
	want := "3 FAILED - -\n" +
		"4 PARTIAL - -\n" +
		"5 NOT RUN - -\n" +
		"410 NOT RUN scripts/live-checks/check-410.sh bash scripts/live-checks/check-410.sh\n" +
		"7 FAILED - -\n"
	if out != want {
		t.Errorf("todo.sh printed:\n%s\nwant:\n%s", out, want)
	}
	for _, absent := range []string{"1 ", "2 ", "6 "} {
		if strings.Contains(out, absent) {
			t.Errorf("todo.sh printed check %q, which has a recorded pass: %s", strings.TrimSpace(absent), out)
		}
	}
}

// TestLiveChecksTodoNoRows: a checklist whose every check passed prints nothing,
// and the JSON form prints an empty list rather than an error.
func TestLiveChecksTodoNoRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "checklist.md")
	const passed = "## Check 1: done (run by you; RUN 2026-01-01: PASS)\n\n**RUN 2026-01-01 (owner): PASSES in full, exit 0.**\n"
	if err := os.WriteFile(path, []byte(passed), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := runTodo(t, path); out != "" {
		t.Errorf("todo.sh printed %q for a checklist with no owed check, want nothing", out)
	}
	if out := strings.TrimSpace(runTodo(t, path, "--json")); out != "[]" {
		t.Errorf("todo.sh --json printed %q, want []", out)
	}
}

// TestLiveChecksTodoRealChecklist: the script reads this repository's own
// checklist and classifies the four checks of 2026-12-06 as their sections read.
// 195, 410 and 411 recorded a pass in full, so they are not owed; 310 passed with
// a row still NOT MEASURED, so it is.
func TestLiveChecksTodoRealChecklist(t *testing.T) {
	path := filepath.Join(testutil.ModuleRoot(), "docs", "gcp-live-checklist.md")
	out := runTodo(t, path)
	byNum := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 {
			byNum[f[0]] = f[1]
		}
	}
	for _, num := range []string{"195", "410", "411"} {
		if _, ok := byNum[num]; ok {
			t.Errorf("Check %s is listed as %s, but its section records a pass in full", num, byNum[num])
		}
	}
	if byNum["310"] != "PARTIAL" {
		t.Errorf("Check 310 is %q, want PARTIAL: its pass still leaves a row NOT MEASURED", byNum["310"])
	}
}
