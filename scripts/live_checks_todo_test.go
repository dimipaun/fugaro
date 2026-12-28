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
// section per class scripts/live-checks/todo.sh decides, and the cases the
// classification exists for: a heading whose words say NOT RUN above a later
// dated pass (which is a pass, because a heading is not a record), a section with
// no record at all, a run that stopped INCOMPLETE with a row UNVERIFIED, a pass
// that only quotes a refusal code carrying the word, and the three shapes of a
// command line (backticked, under pwsh, named by its own path).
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

## Check 14: RETIRED (2026-01-01) — a check taken off the list

**RETIRED.** Gone.

## Check 15: WAIVED by the owner (2026-01-01) — a check nobody owes

**WAIVED.** Covered by tests.

## Check 8: a run that stopped short (run by you; RAN 2026-04-04, INCOMPLETE)

**RAN 2026-04-04: INCOMPLETE (exit 3).** PASS: ` + "`installation`" + `, ` + "`belong`" + `. UNVERIFIED: ` + "`iam-workflow-job`" + `.

## Check 9: a pass that quotes a refusal code (run by you; RUN 2026-04-05: PASS)

**RUN 2026-04-05: PASSED.** The outsider row read ` + "`403` `unverified_run_identity`" + `, as expected.

## Check 311: a check that runs under pwsh (run by you; NOT RUN)

**The commands.**

` + "```sh" + `
pwsh -NoProfile -File scripts/live-checks/check311.ps1 -Project <fugaro project>
pwsh -NoProfile -File scripts/live-checks/check311.ps1 -Project <fugaro project> -DryRun
` + "```" + `

## Check 12: a command named by its own path (run by you; NOT RUN)

scripts/live-checks/check-410.sh --second-workspace <sandbox>

## Check 13: a command continued over two lines (run by you; NOT RUN)

**The command.**

` + "```sh" + `
bash scripts/live-checks/check-13.sh --project <throwaway-id> \
  --billing-account <ID> --repo <owner>/<sandbox>
` + "```" + `

## Check 14: a verdict written with its date (run by you; PASSED 2026-01-05)

**PASSED 2026-01-05, owner: all rows.**

## Check 15: a dated failure under a stale heading (run by you; NOT RUN)

**FAILED 2026-01-06, owner: the loop row.**

## Check 16: a pass written as PASS, with a comma (run by you; PASS, 2026-01-07)

**PASS, 2026-01-07.** Every row.

## Check 17: a run recorded in mixed case (run by you; NOT RUN)

**Ran 2026-01-08 (owner): exit 2, the scope fact FAILED.**

## Check 18: a wrapped line of prose is no record (run by you; PASSED 2026-01-09)

**PASSED 2026-01-09.** Every row.

The plan had been written for a run that an earlier note says
FAILED 2026-01-10 and that never took place.

## Check 19: a longer word ending in a marker is no record (run by you; FAILED 2026-01-11, with the BYPASS 2026-01-12 still in place)

**FAILED 2026-01-11.** The gate row.

## Check 20: a record directly under another (run by you; NOT RUN)

**Ran 2026-01-13 (owner): the scope fact FAILED.**
Ran 2026-01-14 (owner): every row PASSED.

## Check 21: a record that opens a code block (run by you; NOT RUN)

` + "```" + `
Ran 2026-01-15 (owner): every row PASSED.
` + "```" + `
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

// TestLiveChecksTodoJSON pins the four classes, the stale heading, the empty
// section, the run that stopped short, and both command forms: only NOT RUN,
// FAILED and PARTIAL come back, one row each.
func TestLiveChecksTodoJSON(t *testing.T) {
	out := runTodo(t, writeTodoFixture(t), "--json")
	var rows []todoRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("todo.sh --json did not print JSON: %v\n%s", err, out)
	}
	// 1, 2, 6, 9, 14, 16, 18, 20 and 21 have a recorded pass and are not rows at all: the point of
	// the list is the checks still owed.
	want := []todoRow{
		{Check: "3", Class: "FAILED"},
		{Check: "4", Class: "PARTIAL"},
		{Check: "5", Class: "NOT RUN"},
		{Check: "410", Class: "NOT RUN", Script: "scripts/live-checks/check-410.sh", Command: "bash scripts/live-checks/check-410.sh"},
		{Check: "7", Class: "FAILED"},
		{Check: "8", Class: "PARTIAL"},
		{Check: "311", Class: "NOT RUN", Script: "scripts/live-checks/check311.ps1", Command: "pwsh -NoProfile -File scripts/live-checks/check311.ps1 -Project <fugaro project>"},
		{Check: "12", Class: "NOT RUN", Script: "scripts/live-checks/check-410.sh", Command: "scripts/live-checks/check-410.sh --second-workspace <sandbox>"},
		{Check: "13", Class: "NOT RUN", Script: "scripts/live-checks/check-13.sh", Command: "bash scripts/live-checks/check-13.sh --project <throwaway-id> --billing-account <ID> --repo <owner>/<sandbox>"},
		{Check: "15", Class: "FAILED"},
		{Check: "17", Class: "FAILED"},
		{Check: "19", Class: "FAILED"},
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
		"7 FAILED - -\n" +
		"8 PARTIAL - -\n" +
		"311 NOT RUN scripts/live-checks/check311.ps1 pwsh -NoProfile -File scripts/live-checks/check311.ps1 -Project <fugaro project>\n" +
		"12 NOT RUN scripts/live-checks/check-410.sh scripts/live-checks/check-410.sh --second-workspace <sandbox>\n" +
		"13 NOT RUN scripts/live-checks/check-13.sh bash scripts/live-checks/check-13.sh --project <throwaway-id> --billing-account <ID> --repo <owner>/<sandbox>\n" +
		"15 FAILED - -\n" +
		"17 FAILED - -\n" +
		"19 FAILED - -\n"
	if out != want {
		t.Errorf("todo.sh printed:\n%s\nwant:\n%s", out, want)
	}
	owed := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			owed[f[0]] = true
		}
	}
	for _, num := range []string{"1", "2", "6", "9", "14", "16"} {
		if owed[num] {
			t.Errorf("todo.sh listed check %s, which has a recorded pass: %s", num, out)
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
// checklist and classifies the checks the review named as their sections read.
// 195, 410, 411 and 96 recorded a pass in full, so they are not owed — 96's
// record quotes the service's own `unverified_run_identity` refusal code, which
// is a code and not a row left unverified — and so did 19 and 20, whose sections
// carried no marker until it was written into them. 310 passed with a row still
// NOT MEASURED, so it is owed; 740 and 1120 passed with the owner's waivers;
// 311's command is its own pwsh one, not its bash test's.
func TestLiveChecksTodoRealChecklist(t *testing.T) {
	path := filepath.Join(testutil.ModuleRoot(), "docs", "gcp-live-checklist.md")
	out := runTodo(t, path, "--json")
	var rows []todoRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("todo.sh --json did not print JSON: %v\n%s", err, out)
	}
	byNum := map[string]todoRow{}
	for _, r := range rows {
		byNum[r.Check] = r
	}
	for _, num := range []string{"195", "410", "411", "96", "19", "20", "740", "1120", "1700", "1701", "340", "640"} {
		if r, ok := byNum[num]; ok {
			t.Errorf("Check %s is listed as %s, but its section records a pass in full", num, r.Class)
		}
	}
	for _, want := range []struct{ num, class, why string }{
		{"472", "PARTIAL", "it passed on an empty store, with the size NOT measured"},
	} {
		if byNum[want.num].Class != want.class {
			t.Errorf("Check %s is %q, want %s: %s", want.num, byNum[want.num].Class, want.class, want.why)
		}
	}
	const (
		want311Script  = "scripts/live-checks/check311.ps1"
		want311Command = "pwsh -NoProfile -File scripts/live-checks/check311.ps1 -Project <fugaro project>"
	)
	if got := byNum["311"]; got.Script != want311Script || got.Command != want311Command {
		t.Errorf("Check 311 is %q / %q, want %q / %q", got.Script, got.Command, want311Script, want311Command)
	}
}
