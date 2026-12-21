package cli

//fugaro:labels doctor

import (
	"bytes"
	"strings"
	"testing"
)

type fakeLogSink struct {
	bytes.Buffer
	path string
}

func (f *fakeLogSink) Path() string { return f.path }
func (f *fakeLogSink) Close() error { return nil }

func withInvocationLog(t *testing.T, path string) {
	t.Helper()
	s, _, _ := newInvocationSink(&fakeLogSink{path: path})
	activeInvocationSink.Store(s)
	t.Cleanup(func() { activeInvocationSink.Store(nil) })
}

func summaryCase() []doctorCheck {
	return []doctorCheck{
		{ID: "gcp-auth", OK: true},
		{ID: "cli-version", Severity: "info", Problem: "the update lookup did not answer"},
		{ID: "base-image", Severity: "warning", Problem: "no base image", Fix: "run `fugaro update`"},
		{ID: "project-layer-copy", Severity: "warning", Problem: "the copy is not the published one", Fix: "run `fugaro config publish`"},
		{ID: "reviews-due-old", Severity: "info", Problem: "the newest report is old", Fix: "keep the cadence with `fugaro runs digest --period day`, or see what is due with `fugaro runs digest --due`"},
	}
}

// TestDoctorSummaryBlock: a screen with something listed ends in the summary:
// the checks that need nothing, a numbered To do list in the blocks' order and
// doctor's own log.
func TestDoctorSummaryBlock(t *testing.T) {
	withInvocationLog(t, "/state/fugaro/logs/doctor-20261219T100000Z-42.log")
	got := doctorDefaultOutput(t, summaryCase())
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	tail := strings.Join(lines[len(lines)-7:], "\n")
	for _, want := range []string{
		"· 2 other checks, nothing to change",
		"To do",
		"  1. run `fugaro update`",
		"  2. run `fugaro config publish`",
		"  3. decide reviews-due-old",
		"Log: /state/fugaro/logs/doctor-20261219T100000Z-42.log",
	} {
		if !strings.Contains(tail, want) {
			t.Errorf("the screen's end lacks %q:\n%s", want, got)
		}
	}
	if !strings.HasPrefix(lines[len(lines)-2], "Log: ") || !isRule(lines[len(lines)-1]) {
		t.Errorf("the log is not the last line above the closing rule:\n%s", got)
	}
}

// TestDoctorSummaryNamesNoForeignLog: inside troubleshoot the root's log is the
// troubleshoot command's, and a doctor summary does not name it.
func TestDoctorSummaryNamesNoForeignLog(t *testing.T) {
	withInvocationLog(t, "/state/fugaro/logs/troubleshoot-20261219T100000Z-42.log")
	got := doctorDefaultOutput(t, summaryCase())
	if strings.Contains(got, "Log:") || !strings.Contains(got, "To do") {
		t.Errorf("the summary names a log that is not doctor's:\n%s", got)
	}
}
