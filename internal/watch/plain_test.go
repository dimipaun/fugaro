package watch

import (
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/task"
)

// RenderPlain shows a repository's finished runs (status, PR, age), a ready one
// with its pull request's link, and lists it nowhere else (#7547).
func TestRenderPlainShowsFinished(t *testing.T) {
	v := View{Repos: []RepoBlock{{Slug: "a", Name: "acme/app"}}}
	v = MergeFinished(v, Config{}, []FinishedRun{
		{Run: "r-ready", Slug: "a", Title: "Fix the bug", Status: "succeeded", Outcome: "ready",
			PRURL: "https://github.com/acme/app/pull/7", PRNumber: 7, FinishedAt: t0.Add(-time.Hour)},
		{Run: "r-failed", Slug: "a", Title: "Half-done", Status: "failed", FinishedAt: t0.Add(-2 * time.Hour)},
	}, t0)
	var b strings.Builder
	if err := RenderPlain(&b, "aurora", v, PlainOptions{}); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	short := func(id string) string { return task.ShortRun(id) } // the frame's own form of a run id
	for _, want := range []string{short("r-ready"), "READY FOR REVIEW", short("r-failed"), "FAILED", "https://github.com/acme/app/pull/7"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "https://github.com/acme/app/pull/7") != 1 {
		t.Fatalf("the ready pull request is listed twice:\n%s", got)
	}
}

// TestRenderPlainFlatRepos: the plain frame draws one RUN table across every
// repository (D3704), with a REPOS column and no per-repository meter or kill
// banner, and a run of a killed repository says `killed` on its own row.
func TestRenderPlainFlatRepos(t *testing.T) {
	v := View{Now: t0, Repos: []RepoBlock{
		{Slug: "acme__app", Name: "acme/app", Counted: 3 * usd, Kill: KillState{On: true}, Runs: []RunRow{
			{Run: "r-live", Repo: "acme/app", AllRepos: []string{"acme/app", "acme/web", "acme/db", "acme/ui"}, RepoKilled: true,
				Title: "Fix the bug", Stage: "coding", Round: "1", HasAge: true, Age: time.Minute},
		}},
		{Slug: "acme__lib", Name: "acme/lib", Counted: 1 * usd, Runs: []RunRow{
			{Run: "r-two", Repo: "acme/lib", AllRepos: []string{"acme/lib"}, Title: "Speed up", Stage: "verify", Round: "2", HasAge: true, Age: 2 * time.Minute},
		}},
	}}
	got := plainFrame(t, v)
	if n := strings.Count(got, "REPOS"); n != 1 {
		t.Fatalf("want exactly one table with a REPOS column, got %d:\n%s", n, got)
	}
	if n := strings.Count(got, "FLAGS"); n != 1 {
		t.Fatalf("want exactly one RUN table, got %d FLAGS heads:\n%s", n, got)
	}
	for _, want := range []string{"app, web +2", "killed"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the flat frame is missing %q:\n%s", want, got)
		}
	}
	// The per-repository meter and kill banner are gone: the frame carries the
	// project's total line and the runs, nothing per repository.
	for _, gone := range []string{"counted $3.00", "KILLED by", "acme/app  counted"} {
		if strings.Contains(got, gone) {
			t.Fatalf("the flat frame still draws %q:\n%s", gone, got)
		}
	}
}

// shortRunView is one repository with an active run and a finished one: the
// two tables of one block, which are the rows the collision rule works over.
func shortRunView(active, finished string) View {
	v := View{Now: t0, Repos: []RepoBlock{{Slug: "a", Name: "acme/app", Runs: []RunRow{
		mkRun(active, "Fix the flaky login test", "coding", nil),
	}}}}
	return MergeFinished(v, Config{}, []FinishedRun{
		{Run: finished, Slug: "a", Title: "Speed up the parser", Status: "succeeded", FinishedAt: t0.Add(-time.Minute)},
	}, t0)
}

// A run's id in the plain frame is the same short form the interactive table
// shows — its last four characters — and never the whole id (spec.md §1, F3):
// the leading characters are the launch stamp, which every run started in the
// same minute shares, so a column of them tells two rows apart no better than
// a column of one. Both tables read the same way, the active one and the
// finished one.
func TestPlainShortRun(t *testing.T) {
	got := plainFrame(t, shortRunView("20261023-021512-abcd", "20261024-030000-ef01"))
	for _, want := range []string{"abcd", "ef01", "Fix the flaky login test"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the plain frame is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "20261023") || strings.Contains(got, "20261024") {
		t.Fatalf("the plain frame prints a launch stamp:\n%s", got)
	}
}

// Two runs whose ids share their last four characters are shown with an
// ending extended one character at a time until the two differ (spec.md §3,
// task.DisplayRuns; the extension crosses the dash), and the extension covers
// a block's two tables at once: an active row and a finished one are printed
// together on this frame, so a collision between them widens both cells.
func TestPlainCollision(t *testing.T) {
	got := plainFrame(t, shortRunView("20261108-115248-3bb2", "20261107-010101-3bb2"))
	for _, want := range []string{"8-3bb2", "1-3bb2"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the colliding ending %q is not in the plain frame:\n%s", want, got)
		}
	}
	if strings.Contains(got, "20261108") || strings.Contains(got, "20261107") {
		t.Fatalf("the plain frame prints a launch stamp:\n%s", got)
	}
}

// A collision is a property of the rows one renderer prints together, not of
// the repository block (spec.md §3, F15/D1706): the plain frame is one text
// frame, so two rows of two different repositories that share their last four
// characters must not leave the frame with the same RUN cell. A rule computed
// per block would print `3bb2` twice here, and a reader who copies one of them
// into a command has named two runs.
func TestPlainCollisionAcrossRepos(t *testing.T) {
	v := View{Now: t0, Repos: []RepoBlock{
		{Slug: "acme__app", Name: "acme/app", Runs: []RunRow{mkRun("20261108-115248-3bb2", "Fix the flaky login test", "coding", nil)}},
		{Slug: "acme__lib", Name: "acme/lib", Runs: []RunRow{mkRun("20261107-010101-3bb2", "Speed up the parser", "coding", nil)}},
	}}
	got := plainFrame(t, v)
	for _, want := range []string{"8-3bb2", "1-3bb2"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the colliding ending %q is not in the plain frame:\n%s", want, got)
		}
	}
	if strings.Count(got, "3bb2") != 2 || strings.Contains(got, " 3bb2 ") {
		t.Fatalf("two rows of the frame share the RUN cell `3bb2`:\n%s", got)
	}
}

// One run id can exist in two repositories (runstore's Locate reports that as
// ambiguous), and no ending tells those two rows apart — the ids are equal. The
// rule answers with the repository in front of the ending (F15), so the cell
// names the row's repository as well as its ending, and the frame's two rows
// never read the same.
func TestPlainSameRunIDTwoRepos(t *testing.T) {
	const id = "20261108-115248-3bb2"
	v := View{Now: t0, Repos: []RepoBlock{
		{Slug: "acme__app", Name: "acme/app", Runs: []RunRow{mkRun(id, "Fix the flaky login test", "coding", nil)}},
		{Slug: "acme__lib", Name: "acme/lib", Runs: []RunRow{mkRun(id, "Speed up the parser", "coding", nil)}},
	}}
	got := plainFrame(t, v)
	for _, want := range []string{"acme__app/3bb2", "acme__lib/3bb2"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the ambiguous row %q is not in the plain frame:\n%s", want, got)
		}
	}
}

// TestRenderPlainWarnsAtEightyPercent: the plain frames have no colour at all,
// so the cap figure they print must carry the 80% warning itself (R5), and the
// threshold is the ratio, not the rounded figure: 79.9% draws "(80%)" and no
// mark.
func TestRenderPlainWarnsAtEightyPercent(t *testing.T) {
	view := func(pct float64) View {
		return View{
			Now: t0, Day: "2026-10-03", Mode: "enforce", Conn: Connection{Kind: ConnLive},
			Project: ProjectLine{Bar: Bar{Has: true, Used: 40 * usd, Cap: 50 * usd, Percent: pct}, Runs: 1},
		}
	}
	plain := func(pct float64, ascii bool) string {
		var b strings.Builder
		if err := RenderPlain(&b, "aurora", view(pct), PlainOptions{ASCII: ascii}); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if got := plain(79.9, false); !strings.Contains(got, "counted $40.00 of $50.00 (80%)") || strings.Contains(got, "⚠") {
		t.Fatalf("79.9%% of the cap must print no warning:\n%s", got)
	}
	if got := plain(80, false); !strings.Contains(got, "counted $40.00 of $50.00 (80% ⚠)") {
		t.Fatalf("80%% of the cap drew no warning:\n%s", got)
	}
	if got := plain(80, true); !strings.Contains(got, "counted $40.00 of $50.00 (80% !)") {
		t.Fatalf("the ascii warning is missing:\n%s", got)
	}
}
