package scripts_test

// The counts script: scripts/status-counts.sh, driven against a fake `fugaro`
// that prints a canned `plan status --all --json` (D3649).
//
// Everything here is hermetic: the fake stands in for the cloud read, so no
// project, run index or pull request is touched, and the only things measured
// are what the script prints from the document and how it compares a row of
// docs/status.md against the counts. The one thing it cannot cover is the real
// join — `plan status` looks up at most 32 pull requests per read, which is why
// the script is a drift hint and its test does not pretend otherwise.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// statusCountsJSON is a three-plan read, cut to the keys the script reads.
// alpha has one confirmed merge, one done task whose merge gh could not answer
// about (the merge-unknown mark) and one not started; beta is wholly merged;
// gamma is one merged of four.
const statusCountsJSON = `{
  "repo": "dimipaun/fugaro",
  "plans": [
    {
      "id": "alpha",
      "artifact": "docs/alpha/implementation-plan.graph.json",
      "plan": "alpha",
      "nodes": [
        {"id": "A1", "state": "done", "closed": true},
        {"id": "A2", "state": "done", "mark": "merge unknown", "closed": false},
        {"id": "A3", "state": "ready", "closed": false}
      ],
      "releases": [],
      "tasks": 3, "closed": 1, "open": 2
    },
    {
      "id": "beta",
      "artifact": "docs/beta/implementation-plan.graph.json",
      "plan": "beta",
      "nodes": [
        {"id": "B1", "state": "done", "closed": true},
        {"id": "B2", "state": "done", "closed": true}
      ],
      "releases": [],
      "tasks": 2, "closed": 2, "open": 0
    },
    {
      "id": "gamma",
      "artifact": "docs/gamma/implementation-plan.graph.json",
      "plan": "gamma",
      "nodes": [
        {"id": "G1", "state": "done", "closed": true},
        {"id": "G2", "state": "ready", "closed": false},
        {"id": "G3", "state": "ready", "closed": false},
        {"id": "G4", "state": "ready", "closed": false}
      ],
      "releases": [],
      "tasks": 4, "closed": 1, "open": 3
    }
  ],
  "totals": {"plans": 3, "tasks": 9, "closed": 4, "open": 5},
  "streams": [],
  "warnings": [],
  "index_complete": true
}`

// runStatusCounts runs scripts/status-counts.sh with a fake `fugaro` on PATH
// that prints planJSON for the one read the script makes, and returns what the
// script printed and its exit code.
func runStatusCounts(t *testing.T, planJSON string, args ...string) (string, int) {
	t.Helper()
	bin := t.TempDir()
	planFile := filepath.Join(t.TempDir(), "plan-status.json")
	writeFile(t, planFile, planJSON)
	fake := filepath.Join(bin, "fugaro")
	writeFile(t, fake, "#!/bin/sh\ncat \"$FAKE_FUGARO_PLAN_STATUS_JSON\"\n")
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(testutil.ModuleRoot(), "scripts", "status-counts.sh")
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_FUGARO_PLAN_STATUS_JSON="+planFile,
	)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("status-counts.sh: %v\n%s", err, out)
		}
		code = exit.ExitCode()
	}
	return string(out), code
}

// runStatusCountsDiff runs the script in --diff mode against a status.md body
// the test wrote.
func runStatusCountsDiff(t *testing.T, planJSON, statusMD string) (string, int) {
	t.Helper()
	statusFile := filepath.Join(t.TempDir(), "status.md")
	writeFile(t, statusFile, statusMD)
	return runStatusCounts(t, planJSON, "--diff", statusFile)
}

// TestStatusCountsPrintsEachGraphedPlan: one line per graphed plan, the plan's
// id and its merged/total.
func TestStatusCountsPrintsEachGraphedPlan(t *testing.T) {
	requireTools(t, "bash", "jq")

	out, code := runStatusCounts(t, statusCountsJSON)
	if code != 0 {
		t.Fatalf("status-counts.sh exited %d:\n%s", code, out)
	}
	for _, want := range []string{"alpha 1/3", "beta 2/2", "gamma 1/4"} {
		if !strings.Contains(out, want) {
			t.Errorf("the counts do not carry %q:\n%s", want, out)
		}
	}
}

// TestStatusCountsLeavesAnUnknownMergeOut: a done task gh could not answer
// about is not merged, so it stays out of the count and is named instead.
func TestStatusCountsLeavesAnUnknownMergeOut(t *testing.T) {
	requireTools(t, "bash", "jq")

	out, _ := runStatusCounts(t, statusCountsJSON)
	if !strings.Contains(out, "alpha 1/3") || strings.Contains(out, "alpha 2/3") {
		t.Errorf("a task whose merge is unknown was counted as merged:\n%s", out)
	}
	if !strings.Contains(out, "unknown: A2") {
		t.Errorf("the task whose merge is unknown is not named:\n%s", out)
	}
}

// TestStatusCountsDiffNamesADriftedRow: --diff flags a row claiming fewer
// merged tasks than the count, and a row whose total differs, and leaves an
// agreeing row alone.
func TestStatusCountsDiffNamesADriftedRow(t *testing.T) {
	requireTools(t, "bash", "jq")

	const md = `# Status

| Spec | Merged | Left |
| --- | --- | --- |
| alpha | 0/3 | A2 in a run |
| beta | 2/2 | nothing |
| gamma | 1/3 | a stale total |
`
	out, code := runStatusCountsDiff(t, statusCountsJSON, md)
	if code != 0 {
		t.Fatalf("status-counts.sh --diff exited %d:\n%s", code, out)
	}
	if !strings.Contains(out, "alpha") || !strings.Contains(out, "0/3") || !strings.Contains(out, "1/3") {
		t.Errorf("a row below the known merged count was not flagged:\n%s", out)
	}
	if !strings.Contains(out, "gamma") || !strings.Contains(out, "1/4") {
		t.Errorf("a row whose total differs was not flagged:\n%s", out)
	}
	if strings.Contains(out, "beta") {
		t.Errorf("a row that agrees with the counts was flagged:\n%s", out)
	}
}

// TestStatusCountsDoesNotFlagAHigherMergedCount: only known merges are a lower
// bound, so a row claiming more than the count is not drift.
func TestStatusCountsDoesNotFlagAHigherMergedCount(t *testing.T) {
	requireTools(t, "bash", "jq")

	const md = `| Spec | Merged | Left |
| --- | --- | --- |
| alpha | 3/3 | nothing |
`
	out, code := runStatusCountsDiff(t, statusCountsJSON, md)
	if code != 0 {
		t.Fatalf("status-counts.sh --diff exited %d:\n%s", code, out)
	}
	if strings.Contains(out, "alpha") {
		t.Errorf("a row claiming more merged tasks than the count was flagged:\n%s", out)
	}
}
