package watch

import (
	"strings"
	"testing"
	"time"
)

func overduePlain(t *testing.T, now, resumeAt time.Time, resumedBy string) string {
	t.Helper()
	v := View{Now: now, Day: "2026-11-24", Mode: "enforce", Conn: Connection{Kind: ConnLive},
		Repos: []RepoBlock{{Slug: "acme-app", Name: "acme/app", Finished: []RunRow{{
			Run: "20261124-081500-4c1a", Slug: "acme-app", Title: "t", Stage: "paused", Paused: true,
			ResumeAt: resumeAt.UnixMilli(), ResumedBy: resumedBy}}}}}
	var b strings.Builder
	if err := RenderPlain(&b, "p", v, nil, PlainOptions{ASCII: true}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestWatchNamesAnOverduePause(t *testing.T) {
	at := time.Date(2026, 11, 24, 9, 25, 0, 0, time.UTC)
	out := overduePlain(t, at.Add(time.Minute), at, "")
	want := "fugaro resume 4c1a"
	if !strings.Contains(out, want) {
		t.Fatalf("no %q in:\n%s", want, out)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, want) && len(l) > 140 {
			t.Fatalf("line over 140: %q", l)
		}
	}
	if strings.Contains(overduePlain(t, at.Add(time.Minute), at, "20261124-092000-7d3e"), "fugaro resume") {
		t.Fatal("a pause already resumed is named")
	}
}

func TestWatchDuePauseUnchanged(t *testing.T) {
	at := time.Date(2026, 11, 24, 9, 25, 0, 0, time.UTC)
	if out := overduePlain(t, at.Add(-time.Minute), at, ""); strings.Contains(out, "fugaro resume") {
		t.Fatalf("a pause not yet due is named:\n%s", out)
	}
}
