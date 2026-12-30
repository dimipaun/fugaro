package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
)

// teeRun is a run on door whose lines land in screen and, once open is called,
// in a real log; secrets are what that log redacts.
type teeRun struct {
	r      *initRun
	screen *bytes.Buffer
	errs   *bytes.Buffer
	secret []string
}

func newTeeRun(t *testing.T, door string, secrets ...string) *teeRun {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", dir)
	cmd := &cobra.Command{}
	tr := &teeRun{screen: &bytes.Buffer{}, errs: &bytes.Buffer{}, secret: secrets}
	cmd.SetOut(tr.screen)
	cmd.SetErr(tr.errs)
	tr.r = &initRun{cmd: cmd, o: &initOptions{door: door}, holdEarly: true}
	tr.r.w = runWriter{r: tr.r, out: tr.screen}
	return tr
}

// open is what the engine does once it has a reporter: open the log, then hand
// it the lines held so far. It returns the log's text after the run closes it.
func (tr *teeRun) open(t *testing.T) func() string {
	t.Helper()
	sink, err := report.OpenLog("update", os.Getenv, runtime.GOOS, time.Now, func() []string { return tr.secret })
	if err != nil {
		t.Fatal(err)
	}
	tr.r.rep = report.New(report.Options{Out: tr.screen, Sink: sink, Brief: true, NoColor: true, Getenv: func(string) string { return "" }})
	tr.r.repLog = sink
	tr.r.flushEarly()
	return func() string {
		_ = sink.Close()
		b, err := os.ReadFile(sink.Path())
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

func TestUpdateRunWriterReachesTheLog(t *testing.T) {
	for _, tc := range []struct {
		door     string
		onScreen bool
	}{{updateDoor.name, false}, {"setup", false}, {"init", true}} {
		tr := newTeeRun(t, tc.door)
		log := tr.open(t)
		fmt.Fprintln(tr.r.w, "an ordinary line")
		got := log()
		if !strings.Contains(got, "an ordinary line") {
			t.Errorf("%s: log lacks the line:\n%s", tc.door, got)
		}
		if on := strings.Contains(tr.screen.String(), "an ordinary line"); on != tc.onScreen {
			t.Errorf("%s: on screen = %v, want %v", tc.door, on, tc.onScreen)
		}
	}
}

func TestUpdateEarlyLinesReachTheLog(t *testing.T) {
	tr := newTeeRun(t, updateDoor.name)
	fmt.Fprintln(tr.r.w, "config pinned: policy 3")
	fmt.Fprintln(tr.r.notes(), "project header")
	fmt.Fprintln(tr.r.progress(), "raw progress")
	if strings.Contains(tr.screen.String(), "config pinned") {
		t.Fatalf("an info line printed before the log opened:\n%s", tr.screen.String())
	}
	got := tr.open(t)()
	for _, want := range []string{"config pinned: policy 3", "project header", "raw progress"} {
		if !strings.Contains(got, want) {
			t.Errorf("log lacks %q:\n%s", want, got)
		}
	}
	if !strings.Contains(tr.errs.String(), "project header") {
		t.Errorf("the project header left the screen:\n%s", tr.errs.String())
	}
}

func TestUpdateEarlyLinesAreRedacted(t *testing.T) {
	const secret = "fixture-value-0042"
	tr := newTeeRun(t, updateDoor.name, secret)
	fmt.Fprintln(tr.r.w, "config pinned: "+secret)
	got := tr.open(t)()
	if strings.Contains(got, secret) || !strings.Contains(got, "config pinned") {
		t.Fatalf("held line not redacted into the log:\n%s", got)
	}
}

func TestReplanNoticeIsLogOnly(t *testing.T) {
	tr := newTeeRun(t, updateDoor.name)
	log := tr.open(t)
	fmt.Fprintf(tr.r.w, "the installation root's %s moved since this run planned it: planning it once more\n", "inputs")
	if strings.Contains(tr.screen.String(), "once more") || !strings.Contains(log(), "once more") {
		t.Fatalf("notice not log-only:\nscreen %q", tr.screen.String())
	}
}

func TestPreLoopInfoLinesAreLogOnly(t *testing.T) {
	tr := newTeeRun(t, updateDoor.name)
	fmt.Fprintln(tr.r.w, "config pinned: policy 3")
	fmt.Fprintln(tr.r.w, "mapped 2 workflows onto 1 catalog entries (0 new)")
	fmt.Fprintln(tr.r.w, "removed x from the local config's job_shapes: no run reads them")
	log := tr.open(t)
	got := log()
	if tr.screen.Len() != 0 || strings.Count(got, "\n") < 3 {
		t.Fatalf("screen %q, log %q", tr.screen.String(), got)
	}
}

func TestInFlightLinesStayOnScreen(t *testing.T) {
	tr := newTeeRun(t, updateDoor.name)
	log := tr.open(t)
	tr.r.warn("one warning")
	tr.r.warn("one warning")
	fmt.Fprintln(tr.r.screen(), "2 runs in flight: update waits for none")
	fmt.Fprint(tr.r.w, "Type the name: ")
	fmt.Fprintln(tr.r.w, "⚠ CONFIRM: a thing")
	got := tr.screen.String()
	for _, want := range []string{"one warning", "runs in flight", "Type the name: ", "CONFIRM"} {
		if !strings.Contains(got, want) {
			t.Errorf("screen lacks %q:\n%s", want, got)
		}
	}
	if n := strings.Count(got, "one warning"); n != 1 {
		t.Errorf("warning printed %d times", n)
	}
	if !strings.Contains(log(), "runs in flight") {
		t.Error("log lacks the in-flight line")
	}
}

func TestFailedStepLinesStayOnScreen(t *testing.T) {
	tr := newTeeRun(t, updateDoor.name)
	// A run whose log could not be opened has nowhere to keep a line (G5, G8).
	tr.r.rep = report.New(report.Options{Out: tr.screen, NoColor: true, Getenv: func(string) string { return "" }})
	fmt.Fprintln(tr.r.w, "config pinned: why the step failed")
	if !strings.Contains(tr.screen.String(), "config pinned: why the step failed") {
		t.Fatalf("a run with no log swallowed a line:\n%s", tr.screen.String())
	}
	held := newTeeRun(t, updateDoor.name)
	fmt.Fprintln(held.r.w, "config pinned: held with no log to come")
	held.r.rep = report.New(report.Options{Out: held.screen, NoColor: true, Getenv: func(string) string { return "" }})
	held.r.flushEarly()
	if !strings.Contains(held.screen.String(), "config pinned: held with no log to come") {
		t.Fatalf("a held line was lost when no log opened:\n%s", held.screen.String())
	}
}

func TestTailStepLinesReachTheLog(t *testing.T) {
	tr := newTeeRun(t, updateDoor.name)
	log := tr.open(t)
	e := &initEngine{r: tr.r}
	e.tailStep("Wrote", func() { fmt.Fprintln(tr.r.w, "edited the thing") })
	e.tailStep("Warns", func() {
		tr.r.res.Warnings = append(tr.r.res.Warnings, "w")
		fmt.Fprintln(tr.r.w, "Warning: no write")
	})
	got := log()
	for _, want := range []string{"edited the thing", "Warning: no write"} {
		if !strings.Contains(got, want) {
			t.Errorf("log lacks %q:\n%s", want, got)
		}
	}
}

// updateLogs is every update log this test's state directory holds, whole:
// the pre-loop info lines are on no screen, so a test that pins one reads here.
func updateLogs(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(logDir(t), "update-*.log"))
	if err != nil || len(files) == 0 {
		t.Fatalf("the run left no update log: %v", err)
	}
	var all strings.Builder
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(b)
	}
	return all.String()
}

func TestRunWithoutAReporterDoorPrintsItsLines(t *testing.T) {
	tr := newTeeRun(t, updateDoor.name)
	tr.r.holdEarly = false
	fmt.Fprintln(tr.r.w, "config pinned: policy 3")
	if !strings.Contains(tr.screen.String(), "config pinned") {
		t.Fatalf("a run that never opens a log swallowed a line:\n%s", tr.screen.String())
	}
}

func TestReviewAccessLinesStayOnScreen(t *testing.T) {
	tr := newTeeRun(t, updateDoor.name)
	r := tr.r
	r.o.firebase, r.o.budgetAdmins, r.o.budgetAdminsChanged, r.o.operatorsChanged = "aurora-fp", []string{"user:ba@example.com"}, true, true
	r.projectName, r.gcpProject = initProjectName, initProject
	e := &initEngine{r: r, lc: &localcfg.Config{Name: initProjectName}, spec: infra.InstallationSpec{RunsBucket: initRunsBucket, StateBucket: initStateBucket,
		Launchers: []string{"user:me@example.com"}, Operators: []string{"group:ops@example.com"}}, adminsRead: true, admins: []string{"user:owner@example.com"}}
	tr.open(t)
	e.reviewScreen(context.Background(), "created by this run")
	got := tr.screen.String()
	for _, want := range []string{"Who gets access", "operators:", "(from the local config)"} {
		if !strings.Contains(got, want) {
			t.Errorf("screen lacks %q:\n%s", want, got)
		}
	}
}

func TestUpperCaseWarningsStayOnScreen(t *testing.T) {
	tr := newTeeRun(t, updateDoor.name)
	tr.open(t)
	fmt.Fprintln(tr.r.w, "config pinned: warning: look")
	fmt.Fprintln(tr.r.w, "mapped WARNING: again")
	if got := tr.screen.String(); !strings.Contains(got, "warning: look") || !strings.Contains(got, "WARNING: again") {
		t.Fatalf("an upper-case warning left the screen:\n%s", tr.screen.String())
	}
}

func TestVerboseDoesNotPrintTeedLinesTwice(t *testing.T) {
	tr := newTeeRun(t, "init")
	sink, err := report.OpenLog("update", os.Getenv, runtime.GOOS, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	tr.r.rep = report.New(report.Options{Out: tr.screen, Sink: sink, Verbose: true, NoColor: true, Getenv: func(string) string { return "" }})
	tr.r.repLog = sink
	fmt.Fprintln(tr.r.w, "once only")
	if n := strings.Count(tr.screen.String(), "once only"); n != 1 {
		t.Fatalf("line printed %d times under --verbose", n)
	}
}

func TestEarlyLineWithNoLogPrintsOnce(t *testing.T) {
	for _, tc := range []struct{ door, line string }{
		{"setup", "Warning: early"},
		{updateDoor.name, "Warning: early"},
		{updateDoor.name, "config pinned: policy 3"},
	} {
		tr := newTeeRun(t, tc.door)
		fmt.Fprintln(tr.r.w, tc.line)
		tr.r.flushEarly()
		if n := strings.Count(tr.screen.String(), tc.line); n != 1 {
			t.Errorf("%s %q printed %d times with no log", tc.door, tc.line, n)
		}
	}
}

func TestEarlyLinesReachTheLogOnce(t *testing.T) {
	tr := newTeeRun(t, updateDoor.name)
	fmt.Fprintln(tr.r.w, "Warning: early")
	fmt.Fprintln(tr.r.w, "config pinned: policy 3")
	got := tr.open(t)()
	for _, want := range []string{"Warning: early", "config pinned: policy 3"} {
		if n := strings.Count(got, want); n != 1 {
			t.Errorf("log holds %q %d times:\n%s", want, n, got)
		}
	}
	if n := strings.Count(tr.screen.String(), "Warning: early"); n != 1 {
		t.Errorf("warning printed %d times", n)
	}
}
