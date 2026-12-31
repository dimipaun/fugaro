package watch

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var overdueAt = time.Date(2026, 11, 24, 9, 25, 0, 0, time.UTC)

func pausedRow(run string, resumeAt time.Time, resumedBy string) RunRow {
	r := RunRow{Run: run, Slug: "acme-app", Title: "t", Stage: "paused", Paused: true, ResumedBy: resumedBy}
	if !resumeAt.IsZero() {
		r.ResumeAt = resumeAt.UnixMilli()
	}
	return r
}

func overdueFrame(t *testing.T, now time.Time, ascii bool, rows ...RunRow) string {
	t.Helper()
	return heldOverdueFrame(t, now, ascii, "null", rows...)
}

// heldOverdueFrame is overdueFrame with hold as the database's config/hold.
func heldOverdueFrame(t *testing.T, now time.Time, ascii bool, hold string, rows ...RunRow) string {
	t.Helper()
	s := NewState()
	put(t, s, SrcConfig, "/", `{"hold":`+hold+`}`, now)
	v := Build(s, now, Config{})
	v.Day, v.Mode, v.Conn = "2026-11-24", "enforce", Connection{Kind: ConnLive}
	v.Repos = []RepoBlock{{Slug: "acme-app", Name: "acme/app", Finished: rows}}
	var b strings.Builder
	if err := RenderPlain(&b, "p", v, nil, PlainOptions{ASCII: ascii}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func overdueLines(out string) []string {
	var ls []string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "resume time") {
			ls = append(ls, l)
		}
	}
	return ls
}

func TestWatchNamesAnOverduePause(t *testing.T) {
	row := pausedRow("20261124-081500-4c1a", overdueAt, "")
	for _, c := range []struct {
		ascii bool
		want  string
	}{
		{true, "! 4c1a is past its resume time: run `fugaro resume 4c1a`"},
		{false, "⚠ 4c1a is past its resume time: run `fugaro resume 4c1a`"},
	} {
		got := overdueLines(overdueFrame(t, overdueAt.Add(16*time.Minute), c.ascii, row))
		if len(got) != 1 || got[0] != c.want {
			t.Fatalf("ascii=%v: got %q, want %q", c.ascii, got, c.want)
		}
		if len(c.want) > 140 {
			t.Fatal("line over 140")
		}
	}
}

func TestWatchOverduePauseBoundary(t *testing.T) {
	row := pausedRow("20261124-081500-4c1a", overdueAt, "")
	grace := overdueAt.Add(15 * time.Minute)
	if got := overdueLines(overdueFrame(t, grace.Add(time.Millisecond), true, row)); len(got) != 1 {
		t.Fatalf("past its grace is overdue: %q", got)
	}
	if got := overdueLines(overdueFrame(t, grace, true, row)); len(got) != 0 {
		t.Fatalf("inside its grace is not overdue: %q", got)
	}
}

func TestWatchPauseUnderAHoldIsNotOverdue(t *testing.T) {
	row := pausedRow("20261124-081500-4c1a", overdueAt, "")
	now := overdueAt.Add(2 * time.Hour)
	lifted := func(ago time.Duration) string {
		return fmt.Sprintf(`{"on":false,"at":%d}`, now.Add(-ago).UnixMilli())
	}
	for name, tc := range map[string]struct {
		hold string
		want int
	}{
		"held":              {`{"global":{"on":true}}`, 0},
		"its repo held":     {`{"repos":{"acme-app":{"on":true}}}`, 0},
		"another repo held": {`{"repos":{"acme-web":{"on":true}}}`, 1},
		"lifted 5m ago":     {`{"global":` + lifted(5*time.Minute) + `}`, 0},
		"its repo's, 5m":    {`{"repos":{"acme-app":` + lifted(5*time.Minute) + `}}`, 0},
		"lifted 20m ago":    {`{"global":` + lifted(20*time.Minute) + `}`, 1},
		"lifted before it":  {`{"global":` + lifted(3*time.Hour) + `}`, 1},
	} {
		if got := overdueLines(heldOverdueFrame(t, now, true, tc.hold, row)); len(got) != tc.want {
			t.Errorf("%s: %q, want %d", name, got, tc.want)
		}
	}
}

func TestWatchOverduePauseSaysNothingElse(t *testing.T) {
	now := overdueAt.Add(time.Hour)
	for name, row := range map[string]RunRow{
		"no instant": pausedRow("20261124-081500-4c1a", time.Time{}, ""),
		"resumed":    pausedRow("20261124-081500-4c1a", overdueAt, "20261124-092000-7d3e"),
		"not paused": {Run: "20261124-081500-4c1a", Slug: "acme-app", Title: "t", Stage: "succeeded", ResumeAt: overdueAt.UnixMilli()},
	} {
		if got := overdueLines(overdueFrame(t, now, true, row)); len(got) != 0 {
			t.Fatalf("%s: %q", name, got)
		}
	}
}

func TestWatchOverduePauseNamesTheWidenedEnding(t *testing.T) {
	a := pausedRow("20261124-081500-4c1a", overdueAt, "")
	b := pausedRow("20261124-091500-4c1a", overdueAt, "")
	got := overdueLines(overdueFrame(t, overdueAt.Add(16*time.Minute), true, a, b))
	if len(got) != 2 {
		t.Fatalf("got %q", got)
	}
	want := []string{
		"! 81500-4c1a is past its resume time: run `fugaro resume 81500-4c1a`",
		"! 91500-4c1a is past its resume time: run `fugaro resume 91500-4c1a`",
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
}

func TestWatchDuePauseUnchanged(t *testing.T) {
	row := pausedRow("20261124-081500-4c1a", overdueAt, "")
	notDue := overdueFrame(t, overdueAt.Add(-time.Minute), true, row)
	want := strings.Join([]string{
		"  FINISHED  REPOS  OUTCOME  RESUME             AGE  BY  PR",
		"  4c1a      app    PAUSED   2026-11-24 09:25Z  -    -   -",
	}, "\n") + "\n"
	if !strings.HasSuffix(strings.TrimRight(notDue, " \n")+"\n", want) {
		t.Fatalf("frame changed:\n%s", notDue)
	}
}
