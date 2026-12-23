package cli

//fugaro:labels update

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/report"
)

func TestRepeatedRepoNoteIsOneLine(t *testing.T) {
	e, out, sink := screenRun(t)
	r := e.r
	r.qs = report.NewStyle(report.Options{})
	for i := range 12 {
		repo := fmt.Sprintf("acme/r%02d", i)
		r.warnRepo(repo, "note: "+repo+"'s own root is not retired here: the policy could not be read")
	}
	e.flushWarnRepeats()
	got := out.String()
	want := "note: each repository's own root is not retired here: the policy could not be read (12 repositories: acme/r00, acme/r01, acme/r02, …)"
	if strings.Count(got, "not retired here") != 1 || !strings.Contains(got, want) {
		t.Errorf("want one line %q:\n%s", want, got)
	}
	if !strings.Contains(sink.String(), "note: acme/r11's own root") {
		t.Errorf("the log lacks the full list:\n%s", sink.String())
	}
	if len(r.res.Warnings) != 12 || !strings.HasPrefix(r.res.Warnings[11], "note: acme/r11's") {
		t.Errorf("the result's warnings changed: %q", r.res.Warnings)
	}
}

func TestDifferentRepoNotesStaySeparate(t *testing.T) {
	e, out, _ := screenRun(t)
	r := e.r
	r.qs = report.NewStyle(report.Options{})
	r.warnRepo("acme/a", "note: acme/a's own root is not retired here: a build of it may still be running")
	r.warnRepo("acme/b", "note: acme/b's own root is not retired here: a run is executing on job-b")
	e.flushWarnRepeats()
	got := out.String()
	for _, want := range r.res.Warnings {
		if !strings.Contains(got, want) {
			t.Errorf("the screen lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "repositories:") {
		t.Errorf("notes that differ were grouped:\n%s", got)
	}
}

func TestRepeatedRepoNoteWithNoLogStaysWhole(t *testing.T) {
	e, out, _ := screenRun(t)
	r := e.r
	r.qs, r.repLog = report.NewStyle(report.Options{}), nil
	for i := range 5 {
		repo := fmt.Sprintf("acme/r%02d", i)
		r.warnRepo(repo, "note: "+repo+" was not enrolled here: no policy")
	}
	if got := out.String(); !strings.Contains(got, "acme/r04") {
		t.Errorf("a run with no log drops a repository:\n%s", got)
	}
}
