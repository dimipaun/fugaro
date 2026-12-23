package cli

//fugaro:labels init

// init_report_test.go is CL5b: `fugaro setup` and `fugaro update` print their
// converge through the reporter — one line per stage, a closing line, the log
// path on a failure — and the run's own output, Terraform's above all, goes to
// the log beside it (D1352, D1354). What the converge owns and must keep
// printing exactly as it did is here too: the confirmations, which are prompts
// and never step lines (G1), and the account a coding agent's session sees,
// which is the same one (G11).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/report"
)

// The marks a step line may start with, in the ASCII alphabet a test's buffer
// gets: colour is off off a terminal (G4), so --ascii's fallback is not in
// play and the symbols are. The list is the reporter's own four, spelled here
// because a test that read them out of the package would pass with any of them
// wrong.
const (
	markDone      = "✔"
	markFailed    = "✖"
	markLeft      = "!"
	markSkipped   = "–"
	markWaiting   = "↳"
	markUnchanged = "="
	markWarned    = "⚠"
)

// stepMarks is every mark a step line opens with: the six ends a step can
// reach (report.Step), the unchanged one among them (D3474).
var stepMarks = []string{markDone, markFailed, markLeft, markSkipped, markUnchanged, markWarned}

// convergeNoise is what the fake Terraform prints on stdout and stderr: the
// progress output a converge used to show in full, and the reason a run keeps
// a log at all.
const convergeNoise = "TERRAFORM-PROGRESS-NOISE"

// applyingRig is updateRig with something to apply: the installation's plan
// reports one change, and every Terraform call prints convergeNoise, so the
// run has both a step that applies and a stream that says so.
func applyingRig(t *testing.T) *initRig {
	t.Helper()
	// The run this rig is for is the one a person is at: their being there is
	// what confirms the stages it applies, now that no flag does (T11).
	fakeTerminal(t)
	r := updateRig(t)
	r.setPlan(t, change("module.installation.google_storage_bucket.runs", "create"))
	r.script["plan"] = map[string]any{"exit": 2, "stdout": convergeNoise + "\n"}
	r.script["apply"] = map[string]any{"exit": 0, "stdout": convergeNoise + "\n"}
	r.save(t)
	return r
}

// reportLines is a run's account as the screen shows it: every non-empty
// line, which for the default view is one per step plus the closing line.
func reportLines(out string) []string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

// waitsRE is the collapsed waiting line: the count of the steps a stop left
// unrun and what they need (report.Waits). It carries a step's own dim mark and
// names no stage, which is the whole of what it is for.
var waitsRE = regexp.MustCompile(`^\d+ steps? not run \(`)

// waitsFor is whether the run says the steps behind a stop wait for target, in
// either number: "16 steps not run (they need project)" or "1 step not run (it
// needs project)".
func waitsFor(got, target string) bool {
	return strings.Contains(got, "steps not run (they need "+target+")") ||
		strings.Contains(got, "step not run (it needs "+target+")")
}

// stepName is the ID of the stage a step line names, or "" for a line that is
// not a step: a stage's own line carries the stage's plain-words name
// (initflow.DisplayName, D3435) and is named back to its ID here, while a line
// of another family — a step of `accounts add`, an image refresh's build —
// carries the one word it was given.
func stepName(line string) string {
	// A confirmation and the plan's review header open with the warned mark too, and are no step.
	if strings.HasPrefix(line, markWarned+" CONFIRM") || strings.HasPrefix(line, markWarned+" Review these first") {
		return ""
	}
	for _, m := range stepMarks {
		rest, ok := strings.CutPrefix(line, m+" ")
		if !ok {
			continue
		}
		if waitsRE.MatchString(rest) {
			return ""
		}
		// A group line of the update's summary block is no step.
		for _, g := range summaryGroupOrder {
			if strings.HasPrefix(rest, g+"  ") {
				return ""
			}
		}
		if name, ok := stageNameOf(rest); ok {
			return name
		}
		name, _, _ := strings.Cut(rest, ":")
		if i := strings.IndexByte(name, ' '); i >= 0 {
			name = name[:i]
		}
		return name
	}
	return ""
}

// stageNameOf is the stage a step line opens with the name of, when it opens
// with one's plain-words name: the line is the plain name and then a detail, a
// colon or nothing.
func stageNameOf(rest string) (string, bool) {
	for _, name := range initflow.Names() {
		if namesStage(rest, initflow.DisplayName(name)) {
			return name, true
		}
	}
	return "", false
}

// namesStage is whether a step line's rest opens with the word w a stage is
// named by, and then a detail, a colon or nothing: never a word that only
// starts with it ("installation" and "installation-2" are two stages).
func namesStage(rest, w string) bool {
	r, ok := strings.CutPrefix(rest, w)
	return ok && (r == "" || strings.HasPrefix(r, " ") || strings.HasPrefix(r, ":"))
}

// stepLineOf is the one line that is the named stage's step, read from either
// the account, which names the stage in plain words (D3435), or from the log,
// which carries its ID — a caller that reads both together gets either.
func stepLineOf(account []string, name string) string {
	for _, l := range account {
		for _, m := range stepMarks {
			rest, ok := strings.CutPrefix(l, m+" ")
			if !ok {
				continue
			}
			if namesStage(rest, initflow.DisplayName(name)) || namesStage(rest, name) {
				return l
			}
		}
	}
	return ""
}

// The things in a run's output that are the run's own and no other run's: the
// elapsed time in the closing line, and the path under a failure or a step
// left for the user — a log is named after the second and the pid, and two
// runs of one process inside one second collide on the name, so the second
// run has no log at all (CL3's OpenLog). A test that compares two runs of one
// rig — the plain run and the same run with one flag's line — normalises
// exactly these and nothing else, because two runs never agree on them.
var (
	elapsedRE    = regexp.MustCompile(`(?m)^(Done|Left for you|Failed) in [0-9.]+s[,.]`)
	fullOutputRE = regexp.MustCompile(`(?m)^ *Log: +.*\n`)
	// helpRE is the line under a failure that names the command explaining it:
	// the run's ID is the log's own name, so two runs never agree on it either
	// (report.Style's Help label).
	helpRE = regexp.MustCompile(`(?m)^ +Help: fugaro troubleshoot .*\n`)
)

// withoutRunOwn is s with those taken out.
func withoutRunOwn(s string) string {
	s = elapsedRE.ReplaceAllString(s, "$1 in <the run's own>,")
	s = helpRE.ReplaceAllString(s, "")
	return fullOutputRE.ReplaceAllString(s, "")
}

// logDir is where a run's log is filed (D1351).
func logDir(t *testing.T) string {
	t.Helper()
	base, err := localcfg.UserDir(os.Getenv, runtime.GOOS, localcfg.DirState)
	if err != nil {
		t.Fatalf("the run has no state directory to keep a log in: %v", err)
	}
	return filepath.Join(base, "fugaro", "logs")
}

// logNames is the logs of cmdName the state directory holds now, for a test that
// wants to read what its own runs add to it and not what earlier tests left
// (logsAdded). Every test in this package writes into one state directory.
func logNames(t *testing.T, cmdName string) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(logDir(t))
	if err != nil {
		return nil
	}
	re := regexp.MustCompile("^" + regexp.QuoteMeta(cmdName) + `-\d{14}-\d+\.log$`)
	names := make(map[string]bool)
	for _, e := range entries {
		if re.MatchString(e.Name()) {
			names[e.Name()] = true
		}
	}
	return names
}

// logsAdded is the account of the runs a test made itself: the logs of cmdName
// that were not there when before was taken, joined, and empty when there are
// none. A test that reads a run's account beside the screen cannot assume the
// run kept a log — two runs of one command in the same second in one process are
// one file name (report.logName is the command, the second and the pid), the
// second of them is refused the name it would share, keeps no log and falls back
// to the screen (G5) — and which of the two a test lands in is the clock's
// business rather than the test's. Reading every log in the directory instead
// would answer with an earlier test's run, which is not this test's to report:
// an assertion that read them would pass with this run printing nothing.
func logsAdded(t *testing.T, before map[string]bool, cmdName string) string {
	t.Helper()
	var all strings.Builder
	dir := logDir(t)
	for name := range logNames(t, cmdName) {
		if before[name] {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		all.Write(b)
	}
	return all.String()
}

// onlyLog reads back the one log a run of cmdName left. One run, one log: a
// second file under this command's name is a bug, and a run that left none
// kept nothing for the failure it may print a path to.
func onlyLog(t *testing.T, cmdName string) (string, string) {
	t.Helper()
	dir := logDir(t)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("the run left no log directory: %v", err)
	}
	re := regexp.MustCompile("^" + regexp.QuoteMeta(cmdName) + `-\d{14}-\d+\.log$`)
	var names []string
	for _, e := range entries {
		if re.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	if len(names) != 1 {
		t.Fatalf("the run left %d logs of %s, want one: %v", len(names), cmdName, names)
	}
	path := filepath.Join(dir, names[0])
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, string(b)
}

// TestUpdateDefaultOutputIsShort: the screen is one line per step that did
// something and the summary block ending on the log's path (D4441, D4447), and
// the Terraform stream that used to be part of it is in the log instead
// (D1352).
func TestUpdateDefaultOutputIsShort(t *testing.T) {
	applyingRig(t)
	out, errOut, err := executeScreen(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if strings.Contains(out+errOut, convergeNoise) {
		t.Errorf("the default view streamed Terraform's own output:\n%s%s", out, errOut)
	}
	lines := reportLines(out)
	if n := len(stepNames(out)); n < 6 {
		t.Fatalf("the run printed %d steps, want update's own list:\n%s", n, out)
	}
	seen := map[string]bool{}
	for _, name := range stepNames(out) {
		if seen[name] {
			t.Errorf("%s is reported twice:\n%s", name, out)
		}
		seen[name] = true
	}
	// The rig has something to apply, so the installation's step is a tick
	// carrying what it did, not a skip or a plan.
	if l := stepLineOf(lines, "installation"); !strings.HasPrefix(l, markDone+" "+initflow.DisplayName(initflow.Installation)+" ") || !strings.Contains(l, "1 cloud resource changed") {
		t.Errorf("the stage that applied does not say so: %q\n%s", l, out)
	}
	path, log := onlyLog(t, "update")
	if !strings.Contains(log, convergeNoise) {
		t.Errorf("the log does not hold Terraform's output:\n%s", log)
	}
	if last := lines[len(lines)-2]; last != "Log: "+path || !isRule(lines[len(lines)-1]) {
		t.Errorf("the screen ends on %q, want the summary block's Log line for %s", last, path)
	}
}

// TestUpdatePlanOnlyKeepsThePlanOnTheTerminal: --plan-only prints the plan in
// plain words and the path of the log the rest of it is in (D3438). The plan's
// own text is the one thing the command exists to show, and Terraform's account
// of it — the addresses — is a raw stream no state puts on a screen any more,
// so the log's path is what keeps it reachable for a run that succeeds and
// names no log the way a failure does.
func TestUpdatePlanOnlyKeepsThePlanOnTheTerminal(t *testing.T) {
	applyingRig(t)
	out, errOut, err := executeScreen(t, "", "update", "--plan-only")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	path, log := onlyLog(t, "update")
	if !strings.Contains(out, "--plan-only: nothing applied") {
		t.Errorf("the run did not stop on its plan-only line:\n%s%s", out, errOut)
	}
	if !strings.Contains(out, "; the log is "+path) {
		t.Errorf("--plan-only does not name the log the plan's own account is in:\n%s", out)
	}
	if !strings.Contains(out, "Plan: 1 to create.") {
		t.Errorf("--plan-only does not print the plan in plain words:\n%s", out)
	}
	// The plan view is the whole of what a plan-only run accounts for — the
	// steps are the converge's, and this run never converges — and the raw
	// stream is in the log alone, which is what the line above points at.
	all := out + errOut
	for _, raw := range []string{convergeNoise, "module.installation.google_storage_bucket.runs"} {
		if strings.Contains(all, raw) {
			t.Errorf("--plan-only put the raw stream on the screen: %q\n%s", raw, all)
		}
	}
	if rows := planViewRows(out); rows < 6 {
		t.Errorf("--plan-only printed %d plan-view rows, want update's own list:\n%s", rows, out)
	}
	for _, want := range []string{convergeNoise, "create module.installation.google_storage_bucket.runs"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log the run names does not hold %q:\n%s", want, log)
		}
	}
}

// TestPlanOnlyKeepsTheWholeReasonInTheLog: the plan view's row is one clause on
// the screen and the whole reason in the run's log (report.Brief), and a
// plan-only run is where that matters most — it prints no step for any stage, so
// the view is the whole of its account, and a reason the screen cut has nowhere
// else to be whole. The reason a stage leaves the person is an instruction, and
// half an instruction is not one.
func TestPlanOnlyKeepsTheWholeReasonInTheLog(t *testing.T) {
	r := newProjectRig(t)
	r.existing(true)
	r.bill.AddAccount(billingAcc, true)
	out, _, _ := r.run(t, true, newProj+"\n"+billingAcc+"\n", "--create-project", "--link-billing", billingAcc, "--plan-only")
	_, log := onlyLog(t, "setup")
	cut := 0
	for _, l := range reportLines(out) {
		i := strings.Index(l, "…")
		if !strings.HasPrefix(l, "  ") || i < 0 {
			continue
		}
		cut++
		head := strings.TrimRight(l[:i], " ")
		whole := logRowOf(log, head)
		if whole == "" {
			t.Errorf("the log does not hold the row the screen cut:\n%s\n%s", l, log)
			continue
		}
		if len(whole) <= len(l) {
			t.Errorf("the log's row is no longer than the screen's, so what the screen cut is nowhere whole:\n%s\n%s", l, whole)
		}
	}
	if cut == 0 {
		t.Fatalf("the plan view cut nothing, so this test proves nothing:\n%s", out)
	}
}

// logRowOf is the plan-view row a screen line was cut from: the row in the run's
// log that begins where the screen's row does, before the ellipsis.
func logRowOf(log, head string) string {
	for _, l := range strings.Split(log, "\n") {
		if strings.HasPrefix(l, head) {
			return l
		}
	}
	return ""
}

// noLogStateDir makes this test's state directory one OpenLog cannot keep a log
// in — a link where its own directory belongs, which is one of the refusals CL3
// names and the one no uid can write around (G5) — and returns the directory
// behind the link, so a test can check that nothing was filed there.
func noLogStateDir(t *testing.T) string {
	t.Helper()
	state, err := localcfg.UserDir(os.Getenv, runtime.GOOS, localcfg.DirState)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	if err := os.RemoveAll(filepath.Join(state, "fugaro")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(state, "fugaro")); err != nil {
		t.Fatal(err)
	}
	return elsewhere
}

// TestUpdateWithoutALogKeepsItsWholeAccount: the brief account is one clause on
// the screen *because* the whole of the reason is in the log (report.Brief), so
// a run that could not open one cuts nothing: the step's reason is the whole of
// it (D1352, G5). What the log held instead — Terraform's own stream and the
// addresses of the plan — is dropped rather than put on the screen, and the
// brief plan is what the person confirming reads (D3438).
func TestUpdateWithoutALogKeepsItsWholeAccount(t *testing.T) {
	applyingRig(t)
	noLogStateDir(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	all := out + errOut
	for _, raw := range []string{convergeNoise, "module.installation.google_storage_bucket.runs"} {
		if strings.Contains(all, raw) {
			t.Errorf("a run with no log put the raw stream on the screen: %q\n%s", raw, all)
		}
	}
	if !strings.Contains(all, "Plan: 1 to create.") {
		t.Errorf("a run with no log printed no plan at all:\n%s", all)
	}
	if strings.Contains(all, "…") {
		t.Errorf("a run with no log cut a reason it had nowhere to keep whole:\n%s", all)
	}
	if strings.Contains(all, "Log:  ") {
		t.Errorf("a run that opened no log printed a path to one:\n%s", all)
	}
}

// TestUpdateFailurePrintsContextAndLogPath: a failed step prints its name, the
// error, the lines of context behind it and the path of the log the rest is in
// — on the screen, because an agent's session with a read-only home cannot
// open the log at all (G8) — and the closing line names the stage it stopped
// at, which is where the next command resumes.
func TestUpdateFailurePrintsContextAndLogPath(t *testing.T) {
	r := applyingRig(t)
	r.script["apply"] = map[string]any{"exit": 1, "stderr": "Error: quota exceeded\n  with google_project_service.quota\n"}
	r.save(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the apply failed, yet the run succeeded:\n%s", out)
	}
	all := out + errOut
	path, log := onlyLog(t, "update")
	for _, want := range []string{
		markFailed + " " + initflow.DisplayName(initflow.Installation),
		"Error: quota exceeded",
		"with google_project_service.quota",
		"Log:  " + path,
		"to resume at " + initflow.DisplayName(initflow.Installation) + ".",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the failure block does not print %q:\n%s", want, all)
		}
	}
	if !strings.Contains(log, convergeNoise) {
		t.Errorf("the log does not hold what the run printed before it failed:\n%s", log)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the path the failure prints is not a file: %v", err)
	}
}

// TestUpdateWithoutALogKeepsItsAccount: a converge whose log could not be
// opened at all — a state directory that is a link, foreign-owned or read-only,
// which is G5's "a run with no log is still a run" — has nowhere to keep the
// run's own output. The account it prints is what a person reads either way: the
// steps, and the plan in plain words. The raw stream goes with the log it had no
// room for (D3438): a screen is not a fallback for it, and the failure block is
// what explains a failure there (G5, G8).
func TestUpdateWithoutALogKeepsItsAccount(t *testing.T) {
	applyingRig(t)
	elsewhere := noLogStateDir(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	all := out + errOut
	if strings.Contains(all, convergeNoise) {
		t.Errorf("the run opened no log and put the raw stream on the screen:\n%s", all)
	}
	if !strings.Contains(all, markDone+" "+initflow.DisplayName(initflow.Installation)) {
		t.Errorf("the run with no log lost its account too:\n%s", all)
	}
	if strings.Contains(all, "Log:  ") {
		t.Errorf("a run that opened no log printed a path to one:\n%s", all)
	}
	// The run's workdir lives under the same state directory and is none of
	// this test's business; a log behind the link is: the refusal is what
	// makes the run fall back to stderr at all.
	var logs []string
	_ = filepath.WalkDir(elsewhere, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".log") {
			logs = append(logs, p)
		}
		return nil
	})
	if len(logs) != 0 {
		t.Errorf("the run kept a log behind the link it should have refused: %v", logs)
	}
}

// TestUpdateVerboseKeepsTheLogOffTheScreen: --verbose is the run's own account
// on the screen as well as in the log, and Terraform's stream is in neither
// place but the log (D3438, G10). The verbose view is the reasons whole — a
// stage's own lines — and not the child's raw output, which TestNoRawTerraformOnScreen
// pins for the plan as well.
func TestUpdateVerboseKeepsTheLogOffTheScreen(t *testing.T) {
	applyingRig(t)
	out, errOut, err := executeScreen(t, "", "update", "-v")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if strings.Contains(out+errOut, convergeNoise) {
		t.Errorf("--verbose streamed the child's raw output:\n%s%s", out, errOut)
	}
	_, log := onlyLog(t, "update")
	if !strings.Contains(log, convergeNoise) {
		t.Errorf("--verbose kept the output off the log:\n%s", log)
	}
}

// TestUpdateLogHoldsTheFullTerraformOutput: the log is the whole of what the
// run's children printed — plan and apply, stdout and stderr — under the
// command's name, and the screen says none of it.
func TestUpdateLogHoldsTheFullTerraformOutput(t *testing.T) {
	r := applyingRig(t)
	r.script["apply"] = map[string]any{"exit": 0, "stderr": "STDERR-NOISE\n"}
	r.save(t)
	out, errOut, err := executeScreen(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	path, log := onlyLog(t, "update")
	if !regexp.MustCompile(`^update-\d{14}-\d+\.log$`).MatchString(filepath.Base(path)) {
		t.Errorf("the log is named %q, want the update door's own name (D1352)", filepath.Base(path))
	}
	for _, want := range []string{convergeNoise, "STDERR-NOISE"} {
		if !strings.Contains(log, want) {
			t.Errorf("the log does not hold %q:\n%s", want, log)
		}
		if strings.Contains(out+errOut, want) {
			t.Errorf("the screen shows what the log is for: %q", want)
		}
	}
	if len(r.ran(t, "apply")) == 0 {
		t.Errorf("the run applied nothing, so the log proves nothing: %q", r.calls(t))
	}
}

// TestUpdateLogRedactsHeldSecretsInTheTerraformStream: the log is redacted
// with the values the converge holds, read at the moment each line is written.
// Terraform's stream is raw today (F6) — only the loop's stage details and
// errors pass a redactor — so this is the wiring that closes it: a value the
// process held from the start, and the slot a stage fills mid-run, both reach
// the sink.
//
// A value split across two writes is the redactor's own contract, pinned by
// CL3's TestRedactsASecretSplitAcrossWrites: what this test can pin is that
// the sink the converge opens is built on that redactor and on the live slots.
func TestUpdateLogRedactsHeldSecretsInTheTerraformStream(t *testing.T) {
	const held = "s3cret"
	old := secretsHeld
	secretsHeld = func() []string { return []string{held} }
	t.Cleanup(func() { secretsHeld = old })
	r := applyingRig(t)
	r.script["apply"] = map[string]any{"exit": 0, "stdout": "applying with " + held + " in the line\n"}
	r.save(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	_, log := onlyLog(t, "update")
	if strings.Contains(log, held) {
		t.Errorf("a held value reached the log:\n%s", log)
	}
	if !strings.Contains(log, report.Redacted) {
		t.Errorf("the log does not hold the redaction marker:\n%s", log)
	}
	if strings.Contains(out+errOut, held) {
		t.Errorf("a held value reached the screen: %s%s", out, errOut)
	}
}

// TestUpdateLogRedactsAValueAStageHoldsMidRun: the sink is redacted with the
// converge's own slots, read at each line, and not with a copy of them taken
// when the log opened. The one case where the two differ is a value a stage
// takes mid-run — initEngine.hold, which the secrets stage calls while it
// stores one (initsecrets.go) — so it goes in the log as the marker and never
// as itself, and a value the stage takes after an earlier one was released is
// covered just the same, since the slots are read as they are at that line.
//
// The value is printed through the stage's own stream, which is what TF.Out is
// (initRun.progress): a Terraform that echoes a value it was handed writes
// exactly there.
func TestUpdateLogRedactsAValueAStageHoldsMidRun(t *testing.T) {
	const (
		first  = "held-through-the-apply"
		second = "held-through-the-next-apply"
	)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	run := newInitRun(cmd, &initOptions{})
	e := &initEngine{r: run}
	run.rep, run.repLog = reporterFor(cmd, "update", e.redaction())
	if run.repLog == nil {
		t.Fatalf("the run opened no log, so this test has none to read")
	}
	t.Cleanup(func() { _ = run.repLog.Close() })
	// hold is the stage: it takes one value, prints it while holding it, and
	// gives the slot back on its way out, exactly as the secrets stage does
	// around its store.
	hold := func(v string) error {
		release, err := e.hold([]byte(v))
		if err != nil {
			return err
		}
		defer release()
		_, err = fmt.Fprintln(run.progress(), "terraform prints "+v+" in its line")
		return err
	}
	st := &engineStage{e: e, name: initflow.Installation, skip: func() string { return "" },
		run: func(context.Context) error {
			if err := hold(first); err != nil {
				return err
			}
			return hold(second)
		}}
	if _, err := initflow.Run(context.Background(), []initflow.Stage{st}, initflow.Options{
		Yes: true, Out: io.Discard, Report: run.rep,
	}); err != nil {
		t.Fatalf("the converge: %v\n%s", err, out.String())
	}
	_, log := onlyLog(t, "update")
	for _, v := range []string{first, second} {
		if strings.Contains(log, v) {
			t.Errorf("a value the stage held reached the log: %q\n%s", v, log)
		}
	}
	if n := strings.Count(log, report.Redacted); n != 2 {
		t.Errorf("the log holds %d redaction markers, want one per held value:\n%s", n, log)
	}
}

// TestUpdateJSONUnchanged: --json is a contract (F8). stdout is one document
// and nothing else — no step line, no ANSI, no carriage return — and the
// human account goes to stderr, where the converge's own writer already went.
//
// --json confirms no step (T7, docs/no-prompt-policy): a run that has one to
// take is refused rather than applied under it, so the run read here is one
// with nothing to confirm — an installation that already matches. That state
// is the first run's: it is the person's own, at this terminal, and it writes
// the local config the rig's fixture only approximates. The --json run that
// follows it is the one read here, and the plan still runs on it: its output is
// what the log has to hold.
func TestUpdateJSONUnchanged(t *testing.T) {
	r := updateRig(t)
	r.script["plan"] = map[string]any{"exit": 0, "stdout": convergeNoise + "\n"}
	r.save(t)
	fakeTerminal(t)
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("the person's own run before the --json one failed: %v\n%s%s", err, out, errOut)
	}
	// Two runs in one second share a log name, and the second then runs with no
	// log and draws the whole account instead of the summary block: clear the
	// first run's log so the --json run always keeps its own.
	for name := range logNames(t, "update") {
		if err := os.Remove(filepath.Join(logDir(t), name)); err != nil {
			t.Fatal(err)
		}
	}
	out, errOut, err := executeStdin(t, "", "update", "--json")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	var res convergeJSON
	if jerr := json.Unmarshal([]byte(out), &res); jerr != nil {
		t.Fatalf("stdout is not one document: %v\n%q", jerr, out)
	}
	if strings.ContainsAny(out, "\x1b\r") || strings.Contains(out, markDone) {
		t.Errorf("a human line reached stdout under --json:\n%q", out)
	}
	if len(res.Stages) == 0 || res.state("installation") == "" {
		t.Errorf("the document does not carry the run's stages: %+v", res.Stages)
	}
	// The account is on stderr in the screen's own shape (A2): this run is the
	// second over the same installation, so it changes nothing, leaves no step
	// line for the installation (D4441) and ends on the summary block (D4447).
	log := newestLog(t, "update")
	if !strings.Contains(errOut, "fugaro update 0.2.0 · ") || !strings.Contains(errOut, "steps unchanged") || !strings.Contains(errOut, "Log: ") {
		t.Errorf("the summary block is not on stderr under --json:\n%s", errOut)
	}
	if !strings.Contains(log, convergeNoise) {
		t.Errorf("a --json run of a mutating command kept no log of its output")
	}
}

// writerAsTerminal makes the reporter treat a test's buffer as a terminal, so
// the rules that draw a line in flight are in play (G4's opposite half).
func writerAsTerminal(t *testing.T) {
	t.Helper()
	old := writerIsTerminal
	writerIsTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { writerIsTerminal = old })
}

// TestUpdateAppliesWithoutAPrompt: the apply takes no confirmation any more
// (T7): a person at the terminal is the whole of it, nothing is typed — --ask
// is the flag that puts the review's question back — and every step of the run
// goes ahead with no prompt on the screen for the reporter to draw over. The
// account is still the reporter's.
func TestUpdateAppliesWithoutAPrompt(t *testing.T) {
	applyingRig(t)
	fakeTerminal(t)
	writerAsTerminal(t)
	// The reporter draws a line in flight only where colour is allowed, and a
	// `TERM=dumb` console is not (G4): without this a machine whose TERM
	// happens to be dumb, which is what a build box's is, would take a
	// different path through the reporter.
	t.Setenv("TERM", "xterm-256color")
	var out, errOut bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetIn(strings.NewReader(initProjectName + "\n"))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(NormalizeArgs([]string{"update"}))
	if err := cmd.Execute(); err != nil {
		t.Fatalf("the run did not apply with nothing typed: %v\n%s%s", err, out.String(), errOut.String())
	}
	if got := out.String(); strings.Contains(got, "Type ") || strings.Contains(got, "[y/N]") {
		t.Errorf("the apply asked a confirmation, and nothing is typed at one:\n%s", got)
	}
	if !strings.Contains(out.String(), "installation") {
		t.Errorf("the run printed no account:\n%s", out.String())
	}
	// The account is the reporter's.
	if !strings.Contains(out.String(), markDone) {
		t.Errorf("the run's steps are not the reporter's:\n%s", out.String())
	}
}

// TestTheRunsOwnWriterTakesTheLineInFlightDown: the converge's own writer is
// where a person's lines go, and the reporter's line in flight is down before
// the first byte of one — a frame drawn on the line a prompt is written on
// swallows the prompt and the answer typed under it (G1). The line comes back
// on the next whole line the run prints: the answer itself is no line of the
// run's (T7 removed the confirmations, and a value is read under a prompt the
// writer keeps down), so a stage that prompts in the middle of its minutes is
// still a stage somebody is watching, and one is open across every stage (the
// loop).
func TestTheRunsOwnWriterTakesTheLineInFlightDown(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	var out bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader("aurora\n"))
	run := newInitRun(cmd, &initOptions{})
	run.rep = report.New(report.Options{Out: &out, Getenv: os.Getenv,
		IsTerminal: func(io.Writer) bool { return true }})
	step := run.rep.Step("installation")
	if _, err := fmt.Fprint(run.w, "Type aurora: "); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.HasSuffix(got, "\r\x1b[KType aurora: ") {
		t.Errorf("the run's own line was written over the line in flight: %q", got)
	}
	if _, err := readConfirmLine(run.in); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.HasSuffix(got, "Type aurora: ") {
		t.Errorf("the answer drew the line in flight back: %q", got)
	}
	if _, err := fmt.Fprintln(run.w, "nothing was changed"); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(drawnLine(got), "installation") {
		t.Errorf("the next whole line did not put the line in flight back: %q", got)
	}
	step.Done("")
}

// TestTheLineStaysDownThroughAWholeQuestion: what a question prints through the
// run's own writer while it is open — the policy stage's diff and the sentences
// above its prompt — is part of the question, so the step's line may not come
// back between its lines: the block and the prompt under it are read as one
// (initRun.asking, G1). The step's line is drawn again once the answer is in.
func TestTheLineStaysDownThroughAWholeQuestion(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	clearAgentMarkers(t)
	fakeTerminal(t)
	var out bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	cmd.SetIn(strings.NewReader("y\n"))
	run := newInitRun(cmd, &initOptions{})
	run.rep = report.New(report.Options{Out: &out, Getenv: os.Getenv,
		IsTerminal: func(io.Writer) bool { return true }})
	step := run.rep.Step("policy")

	if err := run.asking(func() error {
		fmt.Fprint(run.w, "the policy node this run writes:\n  allow_repos: [aurora]\n")
		ok, err := askAtTerminal(cmd, policyReseedWhat+"?", initflow.AskRefusal)
		if err == nil && !ok {
			err = errors.New("the question was not answered yes")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}

	got := out.String()
	at := strings.Index(got, "\r\x1b[Kthe policy node this run writes:")
	if at < 0 {
		t.Fatalf("the question's block was not written on a line of its own:\n%q", got)
	}
	want := "\r\x1b[Kthe policy node this run writes:\n  allow_repos: [aurora]\n" +
		policyReseedWhat + "? [y/N]: "
	if !strings.HasPrefix(got[at:], want) {
		t.Errorf("the question is not one block with its prompt under it:\n got %q\nwant %q", got[at:], want)
	}
	if !strings.Contains(drawnLine(got), "policy") {
		t.Errorf("the answer did not put the step's line back: %q", got)
	}
	step.Done("")
}

// TestAMidStageConfirmationIsNeverDrawnOver is the round-3 finding, on the
// layer stage's re-seed: the confirmation a stage asks is the shared
// confirmStageWrite, which holds the command rather than the run. Asked with a
// step of the run's own open (a step is open across every stage), it landed on
// the line the spinner had drawn — the frame and then the banner, with no clear
// between them — and the redraw every 100ms kept painting the frame over the
// banner. Nothing is typed under it now (T7, docs/no-prompt-policy): the banner
// is the whole of the question, and what answers it is the person being there.
func TestAMidStageConfirmationIsNeverDrawnOver(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	clearAgentMarkers(t)
	fakeTerminal(t)
	writerAsTerminal(t)
	r := newLayerStageRig(t, testProjectLayer, localEdit, "3")
	run := r.s.e.r
	run.rep = report.New(report.Options{Out: r.out, Getenv: os.Getenv, IsTerminal: writerIsTerminal})
	// The loop opens the stage's step as it enters it (initflow's converge),
	// which is what makes this a prompt asked mid-stage and not one before the
	// first step — the shape TestConfirmPromptsAreNeverSuppressed covers.
	step := run.rep.Step(initflow.Layer)
	aStageConfirmsMidStageWithNothingTyped(t, run, r.out, "note: ", func() error {
		_, err := r.s.Apply(context.Background(), initflow.Env{Interactive: true})
		return err
	})
	step.Done("")
}

// TestThePolicyStagesConfirmationIsNeverDrawnOver is the finding's own repro:
// the policy migration prints its diff through the run's own writer and asks
// confirmStageWrite from inside the step the loop opened for the stage, so the
// banner's line is the one the frame was drawn on. Its confirmation reads
// nothing (T7): the write it confirms loses no data.
func TestThePolicyStagesConfirmationIsNeverDrawnOver(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	clearAgentMarkers(t)
	fakeTerminal(t)
	writerAsTerminal(t)
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), derivedV3Node(nil))
	h := newMigrationRig(t, f, &initOptions{})
	run := h.s.e.r
	run.rep = report.New(report.Options{Out: h.out, Getenv: os.Getenv, IsTerminal: writerIsTerminal})
	step := run.rep.Step(initflow.Policy)
	aStageConfirmsMidStageWithNothingTyped(t, run, h.out, "note: ", func() error {
		_, err := h.s.Apply(context.Background(), initflow.Env{Interactive: true})
		return err
	})
	step.Done("")
}

// TestTheWorkspaceStagesConfirmationIsNeverDrawnOver is the same finding on the
// update door's second stage that asks a confirmation of its own: the workspace
// publish prints its diff and asks confirmStageWrite, and asked through the
// command's own writer with no question in flight it landed on the line the
// spinner had drawn, with the redraw painting the frame over the CONFIRM block
// and over the project's name typed under it (G1). The write this test confirms
// is a removal — the published node lists a member the record no longer
// declares — and the person is asked nothing at it (T15, docs/no-prompt-policy:
// the session answers for this step, and the banner is the whole of what they
// read).
func TestTheWorkspaceStagesConfirmationIsNeverDrawnOver(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	fakeTerminal(t)
	writerAsTerminal(t)
	// The workspace's own project is the one the shared confirmation names in
	// its banner (initProjectName), so this home is the workspace-alpha one's
	// installation with the owner's table under that name: the record this stage
	// publishes is named after the project that declares it.
	h := newWSUpdateHome(t, "")
	h.add(t, initProjectName, "aurora-gcp", wsOwnerTable)
	h.selectProject(t, initProjectName)
	wsPublishedNode(t, h.project(t, initProjectName), initProjectName,
		[]any{wsPublishedMember("member-b", "owner/repo-a", "owner/repo-b"), wsPublishedMember("member-c", "owner/repo-c")}, 0)
	r := newWSUpdateRig(t, h)
	run := r.s.e.r
	run.rep = report.New(report.Options{Out: r.out, Getenv: os.Getenv, IsTerminal: writerIsTerminal})
	step := run.rep.Step(initflow.Workspace)
	aStageConfirmsMidStageWithNothingTyped(t, run, r.out, "note: ", func() error {
		_, err := r.s.Apply(context.Background(), initflow.Env{Interactive: true})
		return err
	})
	step.Done("")
}

// aStageConfirmsMidStageWithNothingTyped holds the stages whose confirmation
// asks nothing (T7 and T15, docs/no-prompt-policy): the banner is the whole of
// the question, so there is no prompt to wait for and no answer to type. What is held is the same G1 property — the line in flight was
// taken down before the banner, so the frame the spinner had drawn is not what
// the person reads the confirmation on — and that the stage went on by itself
// instead of putting a question to a session it can read nothing from.
func aStageConfirmsMidStageWithNothingTyped(t *testing.T, run *initRun, out *syncBuf, head string, ask func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- ask() }()

	waitForOutput(t, out, head)
	shown := out.String()
	at := strings.Index(shown, head)
	if before := shown[:at]; !strings.HasSuffix(before, "\r\x1b[K") && !strings.HasSuffix(before, "\n") {
		t.Errorf("the spinner drew the confirmation over its own line: %q", before)
	}
	if nl := strings.Index(shown[at:], "\n"); nl < 0 {
		t.Fatalf("the confirmation's banner never ended, so it cannot be read as its own line:\n%q", shown[at:])
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the stage: %v\n%s", err, out.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("the stage is still waiting for something after its confirmation:\n%q", out.String())
	}
	if got := out.String(); strings.Contains(got, "Type ") || strings.Contains(got, "[y/N]") {
		t.Errorf("the stage asked a person to type at the confirmation:\n%s", tail(got, 400))
	}
}

// tail is the last n bytes of s, or all of it.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// drawnLine is the last line the reporter drew on the terminal's own line:
// everything after the last carriage return, which is where a redraw returns
// to. The line in flight carries its step's name and how long it has run, so a
// test asking whether it is up asks this rather than the whole screen's tail.
func drawnLine(s string) string {
	if i := strings.LastIndex(s, "\r"); i >= 0 {
		return s[i:]
	}
	return s
}

// spinWatch is three of the reporter's redraw intervals (spinInterval is
// 100ms): the length of quiet that says its spinner is down, because a spinner
// that is up cannot stay silent for it.
const spinWatch = 300 * time.Millisecond

// waitForOutput blocks until a run driven from another goroutine has written
// at, or fails the test: the screen this test has to be looking at.
func waitForOutput(t *testing.T, out *syncBuf, at string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !strings.Contains(out.String(), at) {
		if time.Now().After(deadline) {
			t.Fatalf("%q was never written:\n%q", at, out.String())
		}
		time.Sleep(time.Millisecond)
	}
}

// stepNames is the stages a run's steps name, in the order the account gives
// them.
func stepNames(out string) []string {
	var names []string
	for _, l := range reportLines(out) {
		if n := stepName(l); n != "" {
			names = append(names, n)
		}
	}
	return names
}

// planViewRows counts the plan view's own rows: the indented "mark status
// stage" lines a plan-only run ends on, which are not steps (nothing was
// opened for them) and so are not counted by stepNames.
func planViewRows(out string) int {
	n := 0
	for _, l := range reportLines(out) {
		if strings.HasPrefix(l, "  "+markDone) || strings.HasPrefix(l, "  "+markSkipped) ||
			strings.HasPrefix(l, "  "+markWaiting) || strings.HasPrefix(l, "  "+markFailed) ||
			strings.HasPrefix(l, "  "+markLeft) {
			n++
		}
	}
	return n
}

// namedLog reads back the log a run's own output points at — the path under a
// failure or a step left for the user — for a test that has to read the whole
// of a reason the step's line carries one clause of (report.Brief).
func namedLog(t *testing.T, out string) string {
	t.Helper()
	m := fullOutputRE.FindString(out)
	if m == "" {
		t.Fatalf("the run names no log, so a reason it shortened is out of reach:\n%s", out)
	}
	b, err := os.ReadFile(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m), "Log:")))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// newestLog reads back the newest log the runs of cmdName in this test have
// left so far — the run that has just finished. onlyLog refuses a test that
// runs the command twice, and a run whose reason the screen shortened keeps the
// whole of it in its log (report.Brief).
func newestLog(t *testing.T, cmdName string) string {
	t.Helper()
	dir := logDir(t)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("the run left no log directory: %v", err)
	}
	re := regexp.MustCompile("^" + regexp.QuoteMeta(cmdName) + `-\d{14}-\d+\.log$`)
	newest := ""
	for _, e := range entries {
		if re.MatchString(e.Name()) && e.Name() > newest {
			newest = e.Name()
		}
	}
	if newest == "" {
		t.Fatalf("no log of %s: every run keeps one", cmdName)
	}
	b, err := os.ReadFile(filepath.Join(dir, newest))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// planRowOf is the plan view's row for one stage, without the view's own
// indent: the row starts with a marker and the status word, which is what a
// test asserting one stage's state reads. It is "" when the view has none.
func planRowOf(out, stage string) string {
	for _, l := range reportLines(out) {
		row, ok := strings.CutPrefix(l, "  ")
		if !ok || todoItemRE.MatchString(l) {
			continue
		}
		for _, f := range strings.Fields(row) {
			if f == stage {
				return row
			}
		}
	}
	return ""
}

// TestUpdateUnderAgentMarkerPrintsTheSameSteps: a coding agent's session sees
// the same account a person's does — the same stages, as the reporter's steps
// — and the marker changes no cloud write (G11). Nor does it change what the
// run may do on a managed installation, which is what these rigs are: the gate
// admits the plan in either session (D55), so the installation step runs in
// both and what the marker changes is the sentence the step prints. (The step
// the marker does keep out of a session is the one no gate judges and a person
// answers for: the project layer's own write, managed_owner_terminal_test.go.)
//
// The account is compared where each run keeps it: the agent's session is one
// `fugaro update` has --json in, so its steps are the stderr half of the rule
// and stdout is the run's document (D3437, agent_json_test.go).
func TestUpdateUnderAgentMarkerPrintsTheSameSteps(t *testing.T) {
	screenOnly(t)
	clearAgentMarkers(t)
	person := applyingRig(t)
	outPerson, _, errPerson := executeScreen(t, "", "update")
	if errPerson != nil {
		t.Fatalf("the person's run: %v\n%s", errPerson, outPerson)
	}
	if len(person.ran(t, "apply")) == 0 {
		t.Fatalf("the person's run applied nothing, so the refusal below proves nothing: %q", person.calls(t))
	}

	t.Setenv("CLAUDECODE", "1")
	agent := applyingRig(t)
	outAgent, errAgentOut, errAgent := executeScreen(t, "", "update")
	if !json.Valid([]byte(strings.TrimSpace(outAgent))) {
		t.Fatalf("an agent's session did not print the run's document on stdout (D3437):\n%s", outAgent)
	}

	// The marker changes what the run may do, not which stages it reached: every
	// stage the agent's account names is one the person's names, in the same
	// order. The agent's account is no longer the person's own up to the stop
	// (D954, U8): the stages between the installation and the plugin waited
	// behind the stop the run made — one waiting line, which is not a step — and
	// the plugin, this machine's own and initflow.MachineLocal, runs past that
	// stop and is named after it. So the agent's steps are the person's, less
	// the ones that only waited.
	// The screen leaves out a step that changed nothing (D4441), so the accounts
	// are compared where every step is: each run's own log.
	personStages := stepNames(namedLog(t, outPerson))
	agentStages := stepNames(namedLog(t, errAgentOut))
	if len(agentStages) == 0 || len(personStages) < len(agentStages) {
		t.Fatalf("the runs' accounts name %v and %v, want the agent's the person's own less the stages that waited:\nperson:\n%s\nagent:\n%s",
			personStages, agentStages, outPerson, errAgentOut)
	}
	rest := personStages
	for _, name := range agentStages {
		i := slices.Index(rest, name)
		if i < 0 {
			t.Errorf("the marker changed the account's steps:\nperson: %v\nagent: %v", personStages, agentStages)
			break
		}
		rest = rest[i+1:]
	}
	// And what the marker does change is in the account too: the agent's run
	// reaches the machine-local plugin stage in both runs.
	if !slices.Contains(agentStages, initflow.Plugin) || !slices.Contains(personStages, initflow.Plugin) {
		t.Errorf("an account does not name the machine-local plugin stage:\nperson: %v\nagent: %v", personStages, agentStages)
	}
	for _, out := range []string{outPerson, errAgentOut} {
		lines := reportLines(out)
		if last := lines[len(lines)-2]; !strings.HasPrefix(last, "Log: ") || !isRule(lines[len(lines)-1]) {
			t.Errorf("the run does not end on the summary's log line and its rule: %q", last)
		}
	}
	// What the marker changes on a managed project is the sentence, and not
	// what the run may do: the gate admits the plan in an agent's session as it
	// does at the owner's own terminal (D55, initflow.AgentProceeded), so the
	// installation step runs in both. The steps the marker does keep out of an
	// agent's session are the ones the gate has no document to judge and a
	// person has to answer for (the layer's own write, managed_owner_terminal_
	// test.go), not these.
	if got := ExitCode(errAgent); got != 0 {
		t.Errorf("the agent's run exits %d, want 0: the gate admits the plan in an agent's session as at the owner's own terminal (D55)", got)
	}
	if n, p := len(agent.ran(t, "apply")), len(person.ran(t, "apply")); n != p || n == 0 {
		t.Errorf("the agent's run applied %d step(s), the person's %d: the marker does not decide what a managed project's admitted plan does", n, p)
	}
	all := outAgent + errAgentOut
	if !strings.Contains(all, initflow.AgentProceeded("CLAUDECODE")) {
		t.Errorf("the step the gate admitted in an agent's session did not say so:\n%s", all)
	}
	if strings.Contains(all, "left for you (installation") {
		t.Errorf("a managed project's admitted step was left for the user:\n%s", all)
	}
}

// TestAskingPausesTheLine: a step running when a question opens has its line
// taken down before the first byte of the question (initRun.asking).
func TestAskingPausesTheLine(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	clearAgentMarkers(t)
	var out bytes.Buffer
	run := newInitRun(NewRootCmd(), &initOptions{})
	run.rep = report.New(report.Options{Out: &out, Getenv: os.Getenv,
		IsTerminal: func(io.Writer) bool { return true }})
	step := run.rep.Step("policy")
	defer step.Done("")
	var during string
	if err := run.asking(func() error {
		during = out.String()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(during, "\r\x1b[K") {
		t.Errorf("the line in flight was not taken down before the question: %q", during)
	}
}
