package cli

//fugaro:labels update

// update_screen_budget_test.go pins the update screen's line budget (D4444) and
// the shape of its summary block (D4447), through the real door over the fake
// installation: a repeat update writes at most 12 lines to the terminal and a
// version change at most 25, plus one per warning (and what a warning carries
// under it), one per To do item (and its heading) and the lines the HARD RULE requires while runs
// are in flight (none here).

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
)

var todoItemRE = regexp.MustCompile(`^\s+\d+\. `)

func isRule(l string) bool {
	l = strings.Replace(l, " SUMMARY ", "", 1)
	return l != "" && strings.Trim(l, "─-") == ""
}

// budgetLines is the screen's lines less the ones the budget allows on top:
// a kept line (screenLine: a warning, what is left for the person, a stop) with
// the lines indented under it, each numbered To do item with its heading, and
// the two rules that fence the summary block.
func budgetLines(out string) (counted, allowed []string) {
	underKept := false
	for _, l := range reportLines(out) {
		switch {
		case strings.TrimSpace(l) == "To do" || l == "" || strings.HasPrefix(l, "Next: ") || todoItemRE.MatchString(l) || isRule(l):
			allowed = append(allowed, l)
		case screenLine(l):
			underKept = true
			allowed = append(allowed, l)
		case underKept && (strings.HasPrefix(l, "  ") || strings.HasPrefix(l, "then ")):
			allowed = append(allowed, l)
		default:
			underKept = false
			counted = append(counted, l)
		}
	}
	return counted, allowed
}

func TestUpdateScreenLineBudgetVersionChange(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	out := screenOf(convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"}))
	counted, _ := budgetLines(out)
	if len(counted) > 25 {
		t.Errorf("a version change writes %d lines besides warnings and To do items, want at most 25:\n%s", len(counted), out)
	}
}

func TestUpdateScreenLineBudgetNoop(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	out, errOut, err := executeScreen(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("the repeat update failed: %v\n%s\n%s", err, out, errOut)
	}
	counted, _ := budgetLines(out)
	if len(counted) > 12 {
		t.Errorf("a repeat update writes %d lines besides warnings and To do items, want at most 12:\n%s", len(counted), out)
	}
}

// TestUpdateScreenPlain: off a terminal the screen is the same lines with no
// ANSI and no redraw (R9, G4), and it ends on the summary block, whose log path
// opens.
func TestUpdateScreenPlain(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	// An alert with no billing account: every stage that carries it warns, which
	// is the repeated warning this test reads the count of.
	r.writeInstallationState(t, `{"version":4,"resources":[{"mode":"managed","type":"google_billing_budget","instances":[{"attributes":{}}]}]}`)
	out := screenOf(convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"}))
	if strings.ContainsAny(out, "\x1b\r") {
		t.Errorf("the screen holds ANSI or a carriage return:\n%q", out)
	}
	lines := reportLines(out)
	if len(lines) == 0 || !strings.HasPrefix(lines[len(lines)-1], "Log: ") {
		t.Fatalf("the screen does not end on the log path:\n%s", out)
	}
	path := strings.TrimPrefix(lines[len(lines)-1], "Log: ")
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the log path the screen names does not open: %v", err)
	}
	for _, l := range lines {
		if isClosingLine(l) {
			t.Errorf("the closing line %q is on the screen, which ends on the summary block:\n%s", l, out)
		}
		if strings.HasSuffix(l, "…") && stepName(l) != "" {
			t.Errorf("a step line is a cut-off detail %q, want its summary or its name:\n%s", l, out)
		}
	}
	// What the run's steps said of a repeated warning, and the line a tail step
	// leaves for the person, are on the screen through the real stages.
	for _, want := range []string{"(×", "acme/app: " + repoNoticePinFile + ": "} {
		if !strings.Contains(out, want) {
			t.Errorf("the screen lacks %q:\n%s", want, out)
		}
	}
	// The count of a warning the stage loop repeated comes with the loop's end,
	// before the first tail step, which the log's order shows.
	_, log := onlyLog(t, "update")
	logged := reportLines(log)
	if first, tail := firstIndexOf(logged, "(×"), tailStepLineIndex(logged, tailStepBudgetMode); first < 0 || tail < 0 || first > tail {
		t.Errorf("the loop's warning counts are not shown before the tail steps (count at %d, tail step at %d):\n%s", first, tail, log)
	}
	var header bool
	for _, l := range lines {
		header = header || strings.HasPrefix(l, "fugaro update ") && strings.Contains(l, " · aurora (proj-1234) · ")
	}
	if !header {
		t.Errorf("the summary has no header naming the release and the project:\n%s", out)
	}
}

// fakeSink is a log the unit tests below read back.
type fakeSink struct{ bytes.Buffer }

func (*fakeSink) Path() string { return "/logs/update.log" }
func (*fakeSink) Close() error { return nil }

// screenRun is an update run with a reporter that keeps a log, the way the
// door builds it (convergeReporter's options).
func screenRun(t *testing.T) (*initEngine, *bytes.Buffer, *fakeSink) {
	t.Helper()
	var out bytes.Buffer
	sink := &fakeSink{}
	rep := report.New(report.Options{Out: &out, Getenv: func(string) string { return "" }, NoColor: true,
		Sink: sink, QuietUnchanged: true, NoClosingLine: true})
	r := &initRun{o: &initOptions{door: updateDoor.name}, rep: rep, repLog: sink, cmd: &cobra.Command{}}
	r.w = runWriter{r: r, out: &out}
	return &initEngine{r: r, lc: &localcfg.Config{Name: "aurora", GCPProject: "proj-1"}}, &out, sink
}

// TestUpdateScreenToDo: the To do list is every stage's and tail step's Todo and
// what is left for the person, once each, and a failed run keeps its "Rerun"
// line above the block (G3).
func TestUpdateScreenToDo(t *testing.T) {
	e, out, sink := screenRun(t)
	e.tailResults = []tailResult{
		{Name: "Raising the budget mode", State: initflow.Changed, Summary: "raised the budget mode", Todo: []string{"Restart sessions"}},
		{Name: "Copying workflow secrets", State: initflow.Done},
		{Name: "Rebuilding the run index", State: initflow.Changed, Summary: "rebuilt the run index"},
	}
	res := &initflow.Result{
		Stages: []initflow.StageResult{
			{Name: initflow.Plugin, State: initflow.Changed, Summary: "installed 1.2.3", Todo: []string{"Restart sessions", "Reload"}},
			{Name: initflow.Images, State: initflow.Failed},
			{Name: initflow.Policy, State: initflow.Done},
		},
		Left: []initflow.Left{{Stage: initflow.Secrets, Text: "Set the key"}},
	}
	e.r.rep.RerunFrom("fugaro update", initflow.Images)
	e.r.rep.Step("Images").Failed(errors.New("boom"), nil)
	out.Reset()
	e.endScreen(res)
	got := out.String()
	for _, want := range []string{
		"Rerun fugaro update to resume at ", "fugaro update ", "aurora (proj-1)",
		"This machine          installed 1.2.3", "Credentials & policy  raised the budget mode",
		"1. Restart sessions", "2. Reload", "3. Set the key", "Log: /logs/update.log", "  3 steps unchanged",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the screen lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "rebuilt the run index") {
		t.Errorf("the run index rebuild is named in the summary:\n%s", got)
	}
	if strings.Count(got, "Restart sessions") != 1 {
		t.Errorf("a To do line given twice is listed twice:\n%s", got)
	}
	if strings.Index(got, "Rerun") > strings.Index(got, "fugaro update ") {
		t.Errorf("the Rerun line is not above the block:\n%s", got)
	}
	if !strings.Contains(sink.String(), "Failed in") {
		t.Errorf("the closing line is not in the log:\n%s", sink.String())
	}
	if strings.Contains(got, "Failed in") {
		t.Errorf("the closing line is on the screen under the block:\n%s", got)
	}
}

// TestUpdateWarnCountShown: a warning prints once, and the end of the step it
// repeated in shows how often (×N), counted per step (D4449).
func TestUpdateWarnCountShown(t *testing.T) {
	e, out, _ := screenRun(t)
	r := e.r
	r.qs = report.NewStyle(report.Options{})
	for range 3 {
		r.warn("the shared config is not valid: ask an operator to run fugaro update again")
	}
	r.warn("a different warning: run fugaro doctor")
	e.flushWarnRepeats()
	got := out.String()
	if strings.Count(got, "the shared config is not valid") != 2 || !strings.Contains(got, "(×3)") {
		t.Errorf("want the warning once, then its count (×3):\n%s", got)
	}
	if strings.Contains(got, "different warning: run fugaro doctor (×") {
		t.Errorf("a warning that came once carries a count:\n%s", got)
	}
	out.Reset()
	for range 2 {
		r.warn("the shared config is not valid: ask an operator to run fugaro update again")
	}
	e.flushWarnRepeats()
	if !strings.Contains(out.String(), "(×2)") {
		t.Errorf("two repeats in a later step show their own count:\n%s", out.String())
	}
	if len(r.res.Warnings) != 6 {
		t.Errorf("--json holds %d warnings, want every one of the 6", len(r.res.Warnings))
	}
}

// TestUpdateScreenLogOnlyAndKept: a plain line of the run goes to the log, and
// what a person must read stays on the screen (D4448, G1).
func TestUpdateScreenLogOnlyAndKept(t *testing.T) {
	e, out, sink := screenRun(t)
	r := e.r
	for _, l := range []string{"history: copied the image\n", "recorded the generation\n"} {
		fmt.Fprint(r.w, l)
	}
	if got := out.String(); strings.Contains(got, "history: copied") || strings.Contains(got, "recorded the generation") {
		t.Errorf("a plain line is on the screen:\n%s", got)
	}
	for _, l := range []string{
		"Warning: something is off: run fugaro doctor\n", "acme/app: needs you: delete the pin\n",
		"stopped at images, fix: run it again\n", "CONFIRM: type the name\n", "2 runs in flight: update waits for none\n",
	} {
		fmt.Fprint(r.w, l)
	}
	got := out.String()
	for _, l := range []string{"history: copied", "recorded the generation"} {
		if !strings.Contains(sink.String(), l) {
			t.Errorf("%q is missing from the log:\n%s", l, sink.String())
		}
	}
	for _, l := range []string{"Warning: something", "needs you", "stopped at", "CONFIRM", "in flight"} {
		if !strings.Contains(got, l) {
			t.Errorf("%q is hidden from the screen:\n%s", l, got)
		}
	}
}

// TestFailedStageShowsItsLines: the lines a stage left to the log reach the
// screen when it fails, and when a prompt follows them (G1, G8); a stage that
// ends well drops them.
func TestFailedStageShowsItsLines(t *testing.T) {
	e, out, _ := screenRun(t)
	r := e.r
	fmt.Fprint(r.w, "step one detail\n")
	r.stageEnded(initflow.StageResult{State: initflow.Changed})
	fmt.Fprint(r.w, "step two detail\n")
	if out.Len() != 0 {
		t.Fatalf("a plain line reached the screen:\n%s", out)
	}
	r.stageEnded(initflow.StageResult{State: initflow.Failed})
	if got := out.String(); got != "step two detail\n" {
		t.Errorf("the failed stage's lines = %q, want only its own", got)
	}
	for _, st := range []initflow.State{initflow.NeedsYou, initflow.Blocked} {
		out.Reset()
		fmt.Fprint(r.w, "what led to it\n")
		r.stageEnded(initflow.StageResult{State: st})
		if got := out.String(); got != "what led to it\n" {
			t.Errorf("a %s stage's lines = %q, want them shown", st, got)
		}
	}
	out.Reset()
	fmt.Fprint(r.w, "the diff to approve\n")
	fmt.Fprint(r.w, "Apply this? ")
	if got := out.String(); got != "the diff to approve\nApply this? " {
		t.Errorf("a prompt does not show the lines before it: %q", got)
	}
	out.Reset()
	opts := e.options()
	if !opts.SummaryOnly || opts.OnStage == nil {
		t.Fatalf("the update door's loop is not told to draw summaries and to replay: %+v", opts)
	}
	fmt.Fprint(r.w, "wired detail\n")
	opts.OnStage(initflow.StageResult{State: initflow.Failed})
	if out.String() != "wired detail\n" {
		t.Errorf("the loop's OnStage does not replay a failed stage: %q", out.String())
	}
}

// TestJobModelCleanupLinesAreConsistent: the per-repository cleanup lines and the
// summary that calls them optional are both log-only on the update screen.
func TestJobModelCleanupLinesAreConsistent(t *testing.T) {
	e, out, sink := screenRun(t)
	e.jobModelLines([]jobModelMapping{{Repo: "acme/app", Workflow: "build", Entry: "go", Named: "other"}}, 1, 1)
	for _, want := range []string{"acme/app: workflows.build: add image_name: go", "mapped 1 workflows"} {
		if strings.Contains(out.String(), want) || !strings.Contains(sink.String(), want) {
			t.Errorf("%q is on the screen or missing from the log:\nscreen:\n%s\nlog:\n%s", want, out, sink.String())
		}
	}
}

// TestUpdateTailStepShowsWarnCount: a tail step that warned the same text
// several times ends with its count, and the next step starts from zero.
func TestUpdateTailStepShowsWarnCount(t *testing.T) {
	e, out, _ := screenRun(t)
	r := e.r
	r.qs = report.NewStyle(report.Options{})
	e.tailStep("Warns", func() {
		for range 3 {
			r.warn("a write did not land: run fugaro update again")
		}
	})
	if got := out.String(); strings.Count(got, "a write did not land") != 2 || !strings.Contains(got, "(×3)") {
		t.Errorf("want the warning once and then its count:\n%s", got)
	}
}

func firstIndexOf(lines []string, sub string) int {
	for i, l := range lines {
		if strings.Contains(l, sub) {
			return i
		}
	}
	return -1
}
