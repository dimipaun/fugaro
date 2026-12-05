package watch

import (
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/task"
)

// RenderPlain shows a repository's finished runs (status, PR, age) and, at
// the end, the "Ready for your review" section (design generic-tool §10.1
// and §10.3): the same information the interactive screen shows, in the
// non-interactive text frame.
func TestRenderPlainShowsFinishedAndReady(t *testing.T) {
	v := View{Repos: []RepoBlock{{Slug: "a", Name: "acme/app"}}}
	v = MergeFinished(v, Config{}, []FinishedRun{
		{Run: "r-ready", Slug: "a", Title: "Fix the bug", Status: "succeeded", Outcome: "ready",
			PRURL: "https://github.com/acme/app/pull/7", PRNumber: 7, FinishedAt: t0.Add(-time.Hour)},
		{Run: "r-failed", Slug: "a", Title: "Half-done", Status: "failed", FinishedAt: t0.Add(-2 * time.Hour)},
	}, t0)
	var b strings.Builder
	if err := RenderPlain(&b, "aurora", v, ReadyRowsOf(v), PlainOptions{}); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	short := func(id string) string { return task.ShortRun(id) } // the frame's own form of a run id
	for _, want := range []string{short("r-ready"), "READY FOR REVIEW", short("r-failed"), "FAILED", "Ready for your review (1)", "https://github.com/acme/app/pull/7", "Fix the bug"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q:\n%s", want, got)
		}
	}
	// Only the ready run appears in the review section, not the failure.
	section := got[strings.Index(got, "Ready for your review"):]
	if strings.Contains(section, short("r-failed")) {
		t.Fatalf("the failure must not be in the review section:\n%s", section)
	}
}

// A ready PR stays in "Ready for your review" even once the recency filter
// (or an empty v with no repositories left at all) has dropped its own
// finished row from the table above: ready is resolved by the caller before
// filtering (design generic-tool §10.1), and RenderPlain only draws the
// resolved list it is given, never recomputing it from v.
func TestRenderPlainReadySurvivesAFilteredView(t *testing.T) {
	v := View{Repos: []RepoBlock{{Slug: "a", Name: "acme/app"}}}
	v = MergeFinished(v, Config{}, []FinishedRun{
		{Run: "r-ready", Slug: "a", Title: "Fix the bug", Status: "succeeded", Outcome: "ready",
			PRURL: "https://github.com/acme/app/pull/7", PRNumber: 7, FinishedAt: t0.Add(-30 * time.Hour)},
	}, t0)
	ready := ReadyRowsOf(v) // resolved before the filter would hide the row
	filtered, _ := Filter{Keep: 6 * time.Hour, KeepCount: 15, FailedKeep: 24 * time.Hour}.Apply(v, nil)
	filtered = DropEmptyFinishedBlocks(filtered)
	if len(filtered.Repos) != 0 {
		t.Fatalf("the fixture should filter down to no repositories at all: %+v", filtered.Repos)
	}
	var b strings.Builder
	if err := RenderPlain(&b, "aurora", filtered, ready, PlainOptions{}); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	if !strings.Contains(got, "Ready for your review (1)") || !strings.Contains(got, "https://github.com/acme/app/pull/7") {
		t.Fatalf("a 30h-old ready PR must still be listed:\n%s", got)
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
		if err := RenderPlain(&b, "aurora", view(pct), nil, PlainOptions{ASCII: ascii}); err != nil {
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
