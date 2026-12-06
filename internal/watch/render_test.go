package watch

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/task"
)

var update = flag.Bool("update", false, "rewrite the golden frames")

func init() { rw.EastAsianWidth = false } // the goldens do not depend on the locale

// golden compares got with testdata/<name>.golden.
func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", name+".golden")
	got = strings.ReplaceAll(got, "\x1b", "<ESC>") + "\n"
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if string(want) != got {
		t.Fatalf("%s differs.\n--- want\n%s--- got\n%s", p, want, got)
	}
}

func frame(v View, w, h int, mod ...func(*RenderOptions)) string {
	o := RenderOptions{Width: w, Height: h, Project: "aurora", Keys: true}
	for _, f := range mod {
		f(&o)
	}
	return Render(v, o).String()
}

func mkRun(id, title, stage string, extra func(*RunRow)) RunRow {
	r := RunRow{Run: id, Slug: "x", Title: title, Stage: stage, Round: "1", Verify: "unit", Models: "opus / sonnet",
		Auth: "api_key", Spent: 1_250_000, HasSpent: true, Age: 12*time.Minute + 3*time.Second, HasAge: true}
	if extra != nil {
		extra(&r)
	}
	return r
}

// fixture is a project with a busy repository (a silent and a near-deadline
// run, an oauth run), a killed one with a lost run, and a quiet one.
func fixture() View {
	bar := func(used, cap budget.Micros) Bar {
		return Bar{Has: true, Used: used, Cap: cap, Percent: float64(used) / float64(cap) * 100}
	}
	return View{
		Now: t0, Day: "2026-10-03", Mode: "enforce", Conn: Connection{Kind: ConnLive, Age: time.Second},
		Project: ProjectLine{Counted: 41 * usd, Spent: 40 * usd, Notional: 3 * usd, Bar: bar(41*usd, 50*usd),
			Burn: Burn{Known: true, PerMin: 120_000, Fast: true}, Runs: 4, RunHours: 0.8},
		Repos: []RepoBlock{
			{Slug: "acme__app", Name: "acme/app", Counted: 30 * usd, Spent: 29 * usd, Notional: 3 * usd, Bar: bar(30*usd, 40*usd),
				Burn: Burn{Known: true, PerMin: 90_000, Fast: true}, Runs: []RunRow{
					mkRun("r-aaaa11", "Fix the flaky login test", "coding", func(r *RunRow) { r.Round = "2"; r.Health = HealthSilent }),
					mkRun("r-bbbb22", "Add pagination to the list endpoint", "review", func(r *RunRow) {
						r.Auth, r.Notional, r.Deadline = "oauth", true, DeadlineNear
					}),
				}},
			{Slug: "acme__lib", Name: "acme/lib", Counted: 11 * usd, Spent: 11 * usd, Bar: bar(11*usd, 10*usd),
				Burn: Burn{}, Kill: KillState{On: true, By: "dimi@x.io", At: t0.Add(-5 * time.Minute), Reason: "runaway loop"},
				Runs: []RunRow{mkRun("r-cccc33", "Refactor the parser", "verify", func(r *RunRow) {
					r.Health, r.Deadline, r.Halted = HealthLost, DeadlineOver, "killed"
				})}},
			{Slug: "acme__docs", Name: "acme/docs", Bar: Bar{}, Burn: Burn{Known: true}, Runs: []RunRow{
				mkRun("r-dddd44", "Typos", "coding", func(r *RunRow) { r.HasSpent, r.Spent, r.HasAge = false, 0, false }),
			}},
		},
	}
}

func TestFrameWide(t *testing.T) {
	got := frame(fixture(), 120, 0)
	golden(t, "wide_120", got)
	// One flat list: no repository heading line, and no per-repository meter
	// or kill banner (D3704). The repository name is never drawn as a heading.
	for _, header := range []string{"acme/app", "acme/lib", "acme/docs", "KILLED by"} {
		if strings.Contains(got, header) {
			t.Fatalf("the frame still groups by repository (%q):\n%s", header, got)
		}
	}
	golden(t, "wide_120_selected_docs", frame(fixture(), 120, 0, func(o *RenderOptions) {
		o.Selected = Cursor{Slug: "acme__docs", Run: "r-dddd44"}
	}))
}

func TestFrameMedium(t *testing.T) { golden(t, "medium_80", frame(fixture(), 80, 0)) }

// The width tier 2 is entered at (tierOf): the narrowest screen that draws
// the run table as columns, where its fixed cells and the title's floor have
// to add up on their own, since there is no elastic slack left to give.
func TestFrameMediumEntryWidth(t *testing.T) { golden(t, "medium_70", frame(fixture(), 70, 0)) }

// The run table's row is complete at the width its cells add up to, and the
// BY column (owner spec 2026-10-22, item 2) is bought out of those cells, not
// out of the screen: a row that does not fit is cut off at the screen's edge
// by rend.line, which takes the flags with it.
// So at the widths the table is drawn whole at, every run row must end before
// the edge: 70 columns and up for tier 2, 120 and up for tier 3 (the width
// the widest golden draws). colsOf does the arithmetic; this pins it.
func TestRunRowsFitAtEachTiersEntryWidth(t *testing.T) {
	v := fixture()
	ids := []string{"aa11", "bb22", "cc33", "dd44"}
	for _, w := range []int{70, 80, 120, 140} {
		got := frame(v, w, 0)
		rows := 0
		for _, l := range strings.Split(got, "\n") {
			row := false
			for _, id := range ids {
				row = row || strings.Contains(l, id)
			}
			if !row {
				continue
			}
			rows++
			if n := dw(stripSGR(l)); n >= w {
				t.Fatalf("width %d: a run row is %d columns, so the edge cut it off:\n%s", w, n, got)
			}
		}
		if rows != len(ids) {
			t.Fatalf("width %d: %d run rows, want %d:\n%s", w, rows, len(ids), got)
		}
	}
}

func TestFrameNarrow(t *testing.T) { golden(t, "narrow_50", frame(fixture(), 50, 0)) }

// At tier 1 (width < 70) a selected run is marked on its own two-line row,
// not just a selected header: runRows' cur glyph must reach the narrow
// layout too, not only the wide table (TestFrameSelectedRunDetail is tier 3).
func TestFrameNarrowSelectedRun(t *testing.T) {
	sel := Cursor{Slug: "acme__app", Run: "r-aaaa11"}
	got := frame(fixture(), 50, 0, func(o *RenderOptions) { o.Selected = sel })
	// The row names the run by the last four characters of its id (item 1).
	if !strings.Contains(got, "▸ "+task.ShortRun("r-aaaa11")) {
		t.Fatalf("selected run not marked at tier 1:\n%s", got)
	}
	if strings.Contains(got, "▸ acme/app") {
		t.Fatalf("header must not also be marked:\n%s", got)
	}
	golden(t, "narrow_50_selected_run", got)
}
func TestFrameTooNarrow(t *testing.T) {
	got := frame(fixture(), 38, 0)
	golden(t, "toonarrow_38", got)
	if got != tooNarrow {
		t.Fatalf("%q", got)
	}
}

func TestFrameLive(t *testing.T) {
	v := fixture()
	v.Conn = Connection{Kind: ConnPolling, Age: 2 * time.Second}
	golden(t, "polling_80", frame(v, 80, 0))
}

func TestFrameStale(t *testing.T) {
	v := fixture()
	v.Conn = Connection{Kind: ConnStale, Age: 47 * time.Second}
	golden(t, "stale_80", frame(v, 80, 0))
}

func TestFrameOffline(t *testing.T) {
	v := fixture()
	v.Conn = Connection{Kind: ConnOffline, Reason: "connection reset", Age: 95 * time.Second}
	golden(t, "offline_100", frame(v, 100, 0))
	// Greyed with colour on: faint, no other colour.
	got := frame(v, 100, 0, func(o *RenderOptions) { o.Color = true })
	if !strings.Contains(got, "\x1b[2m") || strings.Contains(got, "\x1b[1;7;31m") {
		t.Fatal("an offline frame is greyed, banners included:\n" + got)
	}
}

func TestFrameRefused(t *testing.T) {
	v := fixture()
	v.Conn = Connection{Kind: ConnRefused, Reason: "access refused"}
	v.Repos, v.Project = nil, ProjectLine{}
	golden(t, "refused_80", frame(v, 80, 0))
}

// A killed repository is no longer a banner of its own: the frame draws one
// flat list, and a run of a killed repository carries the kill on its own row
// (D3704), the way the plain table already says it.
func TestFrameKilledRepo(t *testing.T) {
	v := fixture()
	v.Repos[1].Runs[0].RepoKilled = true // acme/lib is killed; Build sets this from the switch
	got := frame(v, 100, 0)
	if strings.Contains(got, "KILLED by") {
		t.Fatalf("a per-repository kill banner is still drawn:\n%s", got)
	}
	var row string
	for _, l := range strings.Split(got, "\n") {
		if strings.Contains(l, task.ShortRun("r-cccc33")) {
			row = l
		}
	}
	if row == "" || !strings.Contains(row, "killed") {
		t.Fatalf("the run of a killed repository must carry the killed flag:\n%s", got)
	}
	golden(t, "killed_repo_100", got)
}

func TestFrameQueued(t *testing.T) {
	v := fixture()
	v = MergeQueued(v, Config{}, []QueuedRun{
		{Run: "r-eeee55", Slug: "acme__app", Workflow: "web", Recipe: "fast", RequestedBy: "a@b.c", LaunchedAt: t0.Add(-2 * time.Minute)},
		{Run: "r-ffff66", Slug: "acme__app", LaunchedAt: t0.Add(-QueuedStuckAfter - time.Minute)},
		{Run: "r-gggg77", Slug: "acme__new", Workflow: "web", LaunchedAt: t0.Add(-30 * time.Second)},
	}, "", t0)
	golden(t, "queued_100", frame(v, 100, 0))
}

func TestFrameQueuedNote(t *testing.T) {
	v := fixture()
	v = MergeQueued(v, Config{}, nil, "runs bucket unreachable: permission denied", t0)
	golden(t, "queued_note_80", frame(v, 80, 0))
}

func TestFrameEmptyProject(t *testing.T) {
	v := View{Now: t0, Day: "2026-10-03", Mode: "observe", Conn: Connection{Kind: ConnLive}}
	golden(t, "empty_80", frame(v, 80, 0))
	v.Conn = Connection{Kind: ConnOffline, Reason: "connecting"}
	golden(t, "connecting_80", frame(v, 80, 0))
}

func TestFramePromptOpen(t *testing.T) {
	golden(t, "prompt_kill_60", frame(fixture(), 60, 0, func(o *RenderOptions) {
		o.Footer = []string{"kill the WHOLE PROJECT: halts every run of aurora and refuses new ones. Type aurora to confirm (Esc cancels): aur_"}
	}))
}

func manyAgents(n int) View {
	v := fixture()
	v.Repos = v.Repos[:1]
	v.Repos[0].Runs = nil
	for i := 0; i < n; i++ {
		v.Repos[0].Runs = append(v.Repos[0].Runs, mkRun(fmt.Sprintf("r-%04d", i), fmt.Sprintf("job number %d", i), "coding", nil))
	}
	v.Repos = append(v.Repos, fixture().Repos[1])
	v.Project.Runs = n + 1
	return v
}

func TestFrameManyAgentsScrolls(t *testing.T) {
	v := manyAgents(200)
	fr := Render(v, RenderOptions{Width: 100, Height: 24, Project: "aurora"})
	if len(fr.Lines) != 24 {
		t.Fatalf("%d lines, want 24", len(fr.Lines))
	}
	golden(t, "many_top_100", fr.String())
	if !strings.Contains(fr.String(), "more below") || fr.MaxScroll < 150 {
		t.Fatalf("no scroll: %+v", fr.MaxScroll)
	}
	mid := Render(v, RenderOptions{Width: 100, Height: 24, Project: "aurora", Scroll: 100})
	golden(t, "many_middle_100", mid.String())
	if !strings.Contains(mid.String(), "more above") || !strings.Contains(mid.String(), "more below") {
		t.Fatal("a middle frame shows both indicators")
	}
	end := Render(v, RenderOptions{Width: 100, Height: 24, Project: "aurora", Scroll: 1 << 20})
	if end.Scroll != end.MaxScroll || strings.Contains(end.String(), "more below") || len(end.Lines) > 24 {
		t.Fatalf("end frame: scroll %d max %d lines %d", end.Scroll, end.MaxScroll, len(end.Lines))
	}
	// Following the selection scrolls back to the second repository's run.
	sel := Render(v, RenderOptions{Width: 100, Height: 24, Project: "aurora", Selected: Cursor{Slug: "acme__lib", Run: "r-cccc33"}, Follow: true})
	if !strings.Contains(sel.String(), task.ShortRun("r-cccc33")) || len(sel.Lines) > 24 {
		t.Fatalf("selected run not shown:\n%s", sel)
	}
}

// Expanding a run near the bottom of a scrolled viewport must bring its
// detail into view, not just its own row: following must track the bottom
// of the selection (the detail's last line), not only its top.
func TestFrameFollowKeepsExpandedDetailVisible(t *testing.T) {
	v := manyAgents(30)
	last := v.Repos[0].Runs[len(v.Repos[0].Runs)-1]
	sel := Cursor{Slug: v.Repos[0].Slug, Run: last.Run}
	for _, w := range []int{50, 80, 120} {
		got := frame(v, w, 14, func(o *RenderOptions) {
			o.Selected, o.Expanded, o.Follow = sel, map[Cursor]bool{sel: true}, true
		})
		if !strings.Contains(got, "deadline") {
			t.Fatalf("width %d: expanded detail scrolled out of view:\n%s", w, got)
		}
	}
}

// A stale cursor (naming a run that is not, or no longer, in the block) must
// mark nothing and must not panic, whether the block has no runs or one.
func TestFrameStaleCursorZeroAndOneRun(t *testing.T) {
	zero := View{Repos: []RepoBlock{{Slug: "a", Name: "a"}}}
	if got := frame(zero, 80, 0, func(o *RenderOptions) { o.Selected = Cursor{Slug: "a", Run: "gone"} }); strings.Contains(got, "▸") {
		t.Fatalf("a stale run cursor on an empty block must mark nothing:\n%s", got)
	}
	one := View{Repos: []RepoBlock{{Slug: "a", Name: "a", Runs: []RunRow{{Run: "r1"}}}}}
	if got := frame(one, 80, 0, func(o *RenderOptions) { o.Selected = Cursor{Slug: "a", Run: "gone"} }); strings.Contains(got, "▸ r1") {
		t.Fatalf("a stale run cursor must not mark the real run:\n%s", got)
	}
}

// A cursor with no run id (a stale selection, since no repository header is a
// row any more) selects no run row, so with Follow on the viewport must not be
// sent off the front of the body.
func TestFrameStaleCursorFollowDoesNotPanic(t *testing.T) {
	v := manyAgents(30)
	got := frame(v, 100, 14, func(o *RenderOptions) {
		o.Selected, o.Follow = Cursor{Slug: v.Repos[0].Slug}, true
	})
	if strings.Contains(got, "▸") {
		t.Fatalf("a stale cursor must mark no run row:\n%s", got)
	}
}

func TestWideRunesClipByWidth(t *testing.T) {
	v := fixture()
	long := strings.Repeat("日本語", 30) + "🚀🚀🚀"
	v.Repos[0].Name = "東京/リポジトリ🚀"
	v.Repos[0].Runs[0].Title = long
	v.Repos[0].Runs[0].Stage = "コーディング中です"
	for _, w := range []int{120, 100, 80, 70, 50, 40} {
		for _, color := range []bool{false, true} {
			got := frame(v, w, 0, func(o *RenderOptions) { o.Color = color })
			for _, l := range strings.Split(got, "\n") {
				if n := dw(stripSGR(l)); n > w {
					t.Fatalf("width %d: line is %d columns: %q", w, n, l)
				}
			}
		}
	}
	// In the wide table the title cell is cut to its column by columns, so
	// the neighbouring cell starts where the header says.
	got := frame(v, 120, 0)
	hdr := strings.Split(got, "\n")[4]
	col := strings.Index(hdr, "STAGE")
	var row string
	for _, l := range strings.Split(got, "\n") {
		if strings.Contains(l, task.ShortRun("r-aaaa11")) {
			row = l
		}
	}
	if strings.Index(row, "コーディ") < 0 {
		t.Fatalf("stage cell missing:\n%s", got)
	}
	if dw(row[:strings.Index(row, "コーディ")]) != dw(hdr[:col]) {
		t.Fatalf("columns do not line up:\n%s\n%s", hdr, row)
	}
}

var sgr = regexp.MustCompile("\x1b\\[[0-9;]*m")

func stripSGR(s string) string { return sgr.ReplaceAllString(s, "") }

func TestNoColorHasNoEscapes(t *testing.T) {
	v := fixture()
	v.Project.Kill.On = true
	for _, w := range []int{120, 80, 50, 38} {
		if got := frame(v, w, 0); strings.Contains(got, "\x1b") {
			t.Fatalf("width %d has an escape: %q", w, got)
		}
	}
}

func TestColourFrameShape(t *testing.T) {
	v := fixture()
	v.Project.Kill = KillState{On: true, By: "ops@x.io", At: t0.Add(-time.Hour), Reason: "budget review"}
	got := frame(v, 100, 0, func(o *RenderOptions) { o.Color = true })
	golden(t, "colour_100", got)
	// Only SGR sequences, each closed by a reset on its line; killed banners
	// are reverse video (readable on light and dark).
	rest := sgr.ReplaceAllString(got, "")
	if strings.Contains(rest, "\x1b") {
		t.Fatal("something other than SGR")
	}
	if !strings.Contains(got, "\x1b[1;7;31m") {
		t.Fatal("killed banner is not reverse video")
	}
	for _, l := range strings.Split(got, "\n") {
		if strings.Count(l, "\x1b[") != 2*strings.Count(l, "\x1b[0m") && strings.Count(l, "\x1b[") != strings.Count(l, "\x1b[0m")*2 {
			t.Fatalf("an unclosed colour on %q", l)
		}
	}
}

func TestAsciiMode(t *testing.T) {
	v := fixture()
	v.Conn = Connection{Kind: ConnStale, Age: 50 * time.Second}
	for _, w := range []int{120, 90, 80, 50} {
		got := frame(v, w, 0, func(o *RenderOptions) { o.ASCII = true; o.Keys = true; o.Footer = []string{"killing..."} })
		for _, l := range strings.Split(got, "\n") {
			for _, r := range l {
				if r > 0x7e {
					t.Fatalf("width %d: non-ASCII %q in %q", w, r, l)
				}
			}
		}
	}
	golden(t, "ascii_80", frame(fixture(), 80, 0, func(o *RenderOptions) { o.ASCII = true }))
}

func TestNotionalAndBurnAndFlagsShown(t *testing.T) {
	got := frame(fixture(), 120, 0)
	for _, want := range []string{"NOTIONAL", "FAST", "SILENT", "LOST", "OVER", "near deadline", "4 runs", "0.8 run-hours", "r2"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(got, "computeUsd") || strings.Contains(got, "compute $") {
		t.Fatal("no compute dollars in M9c")
	}
}

func TestSlugNeverRendered(t *testing.T) {
	v := fixture()
	v.Repos[0].Slug = "SLUG-SECRET-KEY"
	if got := frame(v, 120, 0); strings.Contains(got, "SLUG-SECRET-KEY") {
		t.Fatal("the wire slug was drawn")
	}
}

// On a short terminal the connection line and the project kill banner come
// first, so the renderer can never cut them.
func TestFrameShortTerminalPinsStatusAndBanner(t *testing.T) {
	v := fixture()
	v.Conn = Connection{Kind: ConnOffline, Reason: "connection lost", Age: 50 * time.Second}
	v.Project.Kill = KillState{On: true, By: "ops@x.io", At: t0.Add(-time.Hour), Reason: "budget review"}
	got := frame(v, 100, 6)
	if n := strings.Count(got, "\n") + 1; n > 6 {
		t.Fatalf("%d lines for 6 rows:\n%s", n, got)
	}
	lines := strings.Split(got, "\n")
	if !strings.Contains(lines[0], "OFFLINE") && !strings.Contains(strings.ToLower(lines[0]), "offline") || !strings.Contains(lines[1], "PROJECT KILLED") {
		t.Fatalf("status and banner must lead:\n%s", got)
	}
	golden(t, "short_6_killed_100", got)
	for h := 1; h <= 12; h++ {
		if n := strings.Count(frame(v, 100, h), "\n") + 1; n > h {
			t.Fatalf("height %d: %d lines", h, n)
		}
	}
}

// The table has no VERIFY and no MODELS column (owner request 2026-10-24):
// the header names neither at any width the table is drawn at.
func TestTableNamesNoVerifyOrModelsColumn(t *testing.T) {
	for _, w := range []int{70, 80, 100, 120, 140} {
		got := frame(fixture(), w, 0)
		for _, col := range []string{"VERIFY", "MODELS"} {
			if strings.Contains(got, col) {
				t.Fatalf("width %d: the table still names the dropped %s column:\n%s", w, col, got)
			}
		}
	}
}

// Verify and the models with the recipe are in the run's expanded detail,
// which is the only place watch shows them now that the table's two trailing
// columns are gone (owner request 2026-10-24). The recipe name is whole here,
// not clipped to a column (it was 24 columns wide in the table).
func TestDetailCarriesVerifyAndModels(t *testing.T) {
	v := fixture()
	long := strings.Repeat("abcdefghij", 3)
	v.Repos[0].Runs[0].Recipe = long
	sel := Cursor{Slug: v.Repos[0].Slug, Run: v.Repos[0].Runs[0].Run}
	got := frame(v, 120, 0, func(o *RenderOptions) {
		o.Selected, o.Expanded = sel, map[Cursor]bool{sel: true}
	})
	for _, want := range []string{"verify", "unit", "models", "opus / sonnet · " + long} {
		if !strings.Contains(got, want) {
			t.Fatalf("the detail must carry %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "VERIFY") || strings.Contains(got, "MODELS") {
		t.Fatalf("the header still names a dropped column:\n%s", got)
	}
}

// A finished row's RUN cell is the table's short form (task.ShortRun), the
// same one every other row shows, not the whole id (owner request 2026-10-24).
// The whole id stays in the run's detail and in --json, the surface the
// commands that take a whole id read it from.
func TestFinishedRowShowsTheShortRunID(t *testing.T) {
	v := fixture()
	full := "20261023-021512-abcd"
	v = MergeFinished(v, Config{}, []FinishedRun{
		{Run: full, Slug: "acme__app", Title: "Fix the login bug", Status: "succeeded",
			Outcome: "draft", PRURL: "https://github.com/acme/app/pull/101", PRNumber: 101,
			FinishedAt: t0.Add(-30 * time.Minute)},
	}, t0)
	got := frame(v, 100, 0)
	var row string
	for _, l := range strings.Split(got, "\n") {
		if strings.Contains(l, "Fix the login bug") && strings.Contains(l, "passed review") {
			row = l
		}
	}
	if row == "" {
		t.Fatalf("no finished row was drawn:\n%s", got)
	}
	if !strings.Contains(row, task.ShortRun(full)) {
		t.Fatalf("the finished row does not show the short id %q: %q", task.ShortRun(full), row)
	}
	if strings.Contains(got, full) || strings.Contains(got, "20261023") {
		t.Fatalf("the finished row shows more than the id's tail:\n%s", got)
	}
}

// A run's id is shown as its LAST four characters: the leading ones are the
// launch stamp (20261023-021512-abcd), which every run started in the same
// minute — every run of the same day, at eight columns — shares, so a prefix
// cannot tell two rows apart (owner spec 2026-10-22, item 1). The expanded
// detail names the id whole, so the short form is never all the screen knows.
func TestRunIDShowsItsLastFourCharacters(t *testing.T) {
	v := fixture()
	a, b := "20261023-021512-abcd", "20261023-021512-ef01"
	v.Repos[0].Runs[0].Run, v.Repos[0].Runs[1].Run = a, b
	for _, w := range []int{120, 80, 50} {
		got := frame(v, w, 0)
		for _, want := range []string{"abcd", "ef01"} {
			if !strings.Contains(got, want) {
				t.Fatalf("width %d: the run id's tail %q is not on the screen:\n%s", w, want, got)
			}
		}
		if strings.Contains(got, "20261023") {
			t.Fatalf("width %d: the launch stamp both runs share is still shown:\n%s", w, got)
		}
	}
	// An id of four characters or fewer is its own short form: nothing is cut.
	short := fixture()
	short.Repos[0].Runs[0].Run = "abc"
	if got := frame(short, 120, 0); !strings.Contains(got, "abc") {
		t.Fatalf("a three-character run id was cut:\n%s", got)
	}
	// The whole id is in the detail, where there is room for it: the short
	// form is what the column shows, not what the screen knows.
	sel := Cursor{Slug: v.Repos[0].Slug, Run: a}
	detail := frame(v, 120, 0, func(o *RenderOptions) { o.Selected, o.Expanded = sel, map[Cursor]bool{sel: true} })
	if !strings.Contains(detail, a) {
		t.Fatalf("the expanded detail must name the whole run id:\n%s", detail)
	}
}

// An expanded run shows its detail: stage and round, verify, the PR, spent,
// the deadline and the models with the recipe (design generic-tool §10.2).
// The design also lists the last action and the token counts; the registry
// has neither field yet (plan Task 3, held out of this release), so this
// golden has no lines for them.
func TestFrameSelectedRunDetail(t *testing.T) {
	v := fixture()
	v.Repos[0].Runs[0].PRURL = "https://github.com/acme/app/pull/42"
	v.Repos[0].Runs[0].DeadlineAt = t0.Add(45 * time.Minute).UnixMilli()
	sel := Cursor{Slug: v.Repos[0].Slug, Run: v.Repos[0].Runs[0].Run}
	got := frame(v, 120, 0, func(o *RenderOptions) {
		o.Selected, o.Expanded = sel, map[Cursor]bool{sel: true}
	})
	if !strings.Contains(got, "▸ "+task.ShortRun("r-aaaa11")) {
		t.Fatalf("selected run not marked:\n%s", got)
	}
	golden(t, "detail-120", got)
}

// Every expanded run shows its detail, not only the selected one: expanded
// is the truth (orchestrator ruling), so two expanded runs in the same
// block both show their lines even though only one can be selected.
func TestFrameEveryExpandedRunShowsDetail(t *testing.T) {
	v := fixture()
	a, b := v.Repos[0].Runs[0], v.Repos[0].Runs[1]
	ca, cb := Cursor{Slug: v.Repos[0].Slug, Run: a.Run}, Cursor{Slug: v.Repos[0].Slug, Run: b.Run}
	got := frame(v, 120, 0, func(o *RenderOptions) {
		o.Selected, o.Expanded = ca, map[Cursor]bool{ca: true, cb: true}
	})
	n := 0
	for _, l := range strings.Split(got, "\n") {
		if strings.HasPrefix(l, "    deadline") { // the detail line, not a FLAGS mention of "deadline"
			n++
		}
	}
	if n != 2 {
		t.Fatalf("want both runs' detail (2 deadline lines), got %d:\n%s", n, got)
	}
}

// At tier 2 the detail models line must still show the recipe suffix, and a
// notional (oauth) run's spent line must still show " NOTIONAL" (design
// generic-tool §10.2): both suffixes are easy to drop by accident at a
// narrower width.
func TestFrameSelectedRunDetailTier2Notional(t *testing.T) {
	v := fixture()
	run := &v.Repos[0].Runs[1] // r-bbbb22: oauth, notional, near deadline
	run.Recipe = "claude-solo"
	sel := Cursor{Slug: v.Repos[0].Slug, Run: run.Run}
	got := frame(v, 80, 0, func(o *RenderOptions) {
		o.Selected, o.Expanded = sel, map[Cursor]bool{sel: true}
	})
	if !strings.Contains(got, "NOTIONAL") {
		t.Fatalf("detail spent line dropped NOTIONAL:\n%s", got)
	}
	if !strings.Contains(got, "claude-solo") {
		t.Fatalf("detail models line dropped the recipe:\n%s", got)
	}
	golden(t, "detail-80-notional", got)
}

// The key line and the help screen must describe what space actually does
// now that the cursor selects runs, not only repositories: it expands a
// run's detail as well as folding a repository.
func TestKeyLineAndHelpNameRunsAndDetail(t *testing.T) {
	got := frame(fixture(), 120, 0, func(o *RenderOptions) { o.Keys = true })
	if !strings.Contains(got, "space expand") {
		t.Fatalf("key line must say expand:\n%s", got)
	}
	if strings.Contains(got, "kill repo") || !strings.Contains(got, "K kill project") {
		t.Fatalf("key line must name K, with no per-repository key:\n%s", got)
	}
	help := frame(fixture(), 120, 0, func(o *RenderOptions) { o.Help = true })
	if !strings.Contains(help, "select a run") {
		t.Fatalf("help must say the cursor selects a run:\n%s", help)
	}
	if !strings.Contains(help, "show/hide the selected run's detail") {
		t.Fatalf("help must describe space's behaviour:\n%s", help)
	}
	if strings.Contains(help, "kill the selected repository") {
		t.Fatalf("help must not offer a per-repository kill:\n%s", help)
	}
}

// The help screen names a and x, the finished-run filter toggle and the
// dismissal key (design generic-tool §10.3, owner spec 2026-10-22, item 4): a
// screen with no way to recall them would leave a viewer unable to discover
// either.
func TestHelpNamesFilterToggleAndDismiss(t *testing.T) {
	help := frame(fixture(), 120, 0, func(o *RenderOptions) { o.Help = true })
	if !strings.Contains(help, "toggle finished runs: recent / all") {
		t.Fatalf("help must describe the a key:\n%s", help)
	}
	if !strings.Contains(help, "dismiss the selected finished run") {
		t.Fatalf("help must describe the x key:\n%s", help)
	}
	// The flags that move the window are named where a viewer looks for the
	// keys, and the line saying so fits an 80-column screen whole (the
	// renderer clips, it does not wrap): a screen left open all afternoon is
	// exactly where someone wonders why a failure disappeared, so the answer
	// must not be the part the clip takes away.
	narrow := frame(fixture(), 80, 0, func(o *RenderOptions) { o.Help = true })
	for _, want := range []string{"--keep and --keep-count move that window", "failed runs included, never for less"} {
		if !strings.Contains(narrow, want) {
			t.Fatalf("the help must name the keep flags in full at 80 columns (%q missing):\n%s", want, narrow)
		}
	}
}

// Two runs of one repository whose ids end in the same four characters are
// shown with the ending the rule extends them to (task.DisplayRuns: one
// character at a time, through the dash), and the table's RUN column widens to
// hold it: the second column starts as many columns further right as the
// extension added, and the widened row still ends inside the screen.
func TestTUIShortRunCollision(t *testing.T) {
	base := frame(fixture(), 120, 0)
	v := fixture()
	v.Repos[0].Runs[0].Run = "20261108-115248-3bb2"
	v.Repos[0].Runs[1].Run = "20261107-010101-3bb2"
	got := frame(v, 120, 0)
	for _, want := range []string{"8-3bb2", "1-3bb2"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the colliding ending %q is not on the screen:\n%s", want, got)
		}
	}
	if strings.Contains(got, "20261108") || strings.Contains(got, "20261107") {
		t.Fatalf("the launch stamp both runs share is still shown:\n%s", got)
	}
	// The RUN cell grew by the two characters the extension added — the
	// second column starts two columns further right — and the title, the
	// elastic cell, gives them up: every column behind the RUN cell holds its
	// place.
	hdr, baseHdr := headerLine(t, got), headerLine(t, base)
	wantTitle := strings.Index(baseHdr, "TITLE") + 2 // the two characters the extension added
	if strings.Index(hdr, "TITLE") != wantTitle {
		t.Fatalf("the RUN column did not widen by the ending's two characters: TITLE at %d, want %d\n%s",
			strings.Index(hdr, "TITLE"), wantTitle, got)
	}
	if strings.Index(hdr, "STAGE") != strings.Index(baseHdr, "STAGE") {
		t.Fatalf("the title did not give the RUN cell its two columns: STAGE at %d, want %d\n%s",
			strings.Index(hdr, "STAGE"), strings.Index(baseHdr, "STAGE"), got)
	}
	for _, l := range strings.Split(got, "\n") {
		if strings.Contains(l, "8-3bb2") || strings.Contains(l, "1-3bb2") {
			if n := dw(stripSGR(l)); n >= 120 {
				t.Fatalf("a widened row is %d columns, so the edge cut it off:\n%s", n, got)
			}
		}
	}
}

// The collision rule is the frame's, not the block's (spec.md §3, F15/D1706):
// the TUI draws one table per repository but one screen, and a person reads the
// screen. Two runs of two repositories that share their last four characters
// are therefore extended against each other, so no two rows of the frame carry
// the same RUN cell; a per-block rule would print `3bb2` for both.
func TestTUIShortRunCollisionAcrossRepos(t *testing.T) {
	v := fixture()
	v.Repos[0].Runs[0].Run = "20261108-115248-3bb2"
	v.Repos[2].Runs[0].Run = "20261107-010101-3bb2"
	got := frame(v, 120, 0)
	for _, want := range []string{"8-3bb2", "1-3bb2"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the colliding ending %q is not on the screen:\n%s", want, got)
		}
	}
	if strings.Count(got, " 3bb2") != 0 {
		t.Fatalf("two rows of one frame share the RUN cell `3bb2`:\n%s", got)
	}
	if strings.Contains(got, "20261108") || strings.Contains(got, "20261107") {
		t.Fatalf("a launch stamp is still shown:\n%s", got)
	}
}

// A run id two repositories both hold has no distinguishing ending at all, so
// the frame shows each row as `<slug>/<ending>` (F15) — the widest RUN cell the
// rule produces. The column takes the width of the whole cell, so the row still
// ends inside the screen and the title, the elastic cell, is what gives the
// columns up.
func TestTUISameRunIDTwoRepos(t *testing.T) {
	const id = "20261108-115248-3bb2"
	v := fixture()
	v.Repos[0].Runs[0].Run = id
	v.Repos[2].Runs[0].Run = id
	got := frame(v, 120, 0)
	for _, want := range []string{"acme__app/3bb2", "acme__docs/3bb2"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the ambiguous row %q is not on the screen:\n%s", want, got)
		}
	}
	for _, l := range strings.Split(got, "\n") {
		if strings.Contains(l, "/3bb2") && dw(stripSGR(l)) >= 120 {
			t.Fatalf("the row with the repository in front of its ending is cut at the edge:\n%s", got)
		}
	}
}

// headerLine is the table's column header line: the one naming RUN and STAGE.
func headerLine(t *testing.T, frame string) string {
	t.Helper()
	for _, l := range strings.Split(frame, "\n") {
		if strings.Contains(l, "RUN") && strings.Contains(l, "STAGE") {
			return l
		}
	}
	t.Fatalf("no column header in the frame:\n%s", frame)
	return ""
}

// The finished-run filter's state leads the key line and is never the part a
// narrow width clips away (design generic-tool §10.3): both wordings must
// show in full at every width the screen supports.
func TestFooterNamesTheView(t *testing.T) {
	for _, w := range []int{60, 80, 120} {
		got := frame(fixture(), w, 0)
		if !strings.Contains(got, "showing active + recent · a: all") {
			t.Fatalf("width %d: filter note missing or clipped:\n%s", w, got)
		}
		golden(t, fmt.Sprintf("footer_%d", w), got)
	}
	all := frame(fixture(), 80, 0, func(o *RenderOptions) { o.FilterAll = true })
	if !strings.Contains(all, "showing all · a: recent") {
		t.Fatalf("--all wording missing:\n%s", all)
	}
}

// "Ready for your review" lists only runs whose outcome is ready (a senior
// ship and a verified passing test, design generic-tool §10.1): a draft
// outcome (passed review on a draft whose test failed) stays out of it even
// though it is also a finished row.
func TestReadyForReviewSection(t *testing.T) {
	v := fixture()
	v = MergeFinished(v, Config{}, []FinishedRun{
		{Run: "20261023-021512-abcd", Slug: "acme__app", Title: "Fix the login bug", Status: "succeeded", Outcome: "ready",
			PRURL: "https://github.com/acme/app/pull/101", PRNumber: 101, FinishedAt: t0.Add(-30 * time.Minute)},
		{Run: "20261023-021512-ef01", Slug: "acme__lib", Title: "Speed up the parser", Status: "succeeded", Outcome: "ready",
			PRURL: "https://github.com/acme/lib/pull/55", PRNumber: 55, FinishedAt: t0.Add(-5 * time.Minute)},
		{Run: "20261023-021512-1122", Slug: "acme__app", Title: "Half-done refactor", Status: "failed", Outcome: "draft",
			PRURL: "https://github.com/acme/app/pull/102", PRNumber: 102, FinishedAt: t0.Add(-10 * time.Minute)},
	}, t0)
	got := frame(v, 100, 0, func(o *RenderOptions) { o.Ready = ReadyRowsOf(v) })
	if !strings.Contains(got, "Ready for your review (2)") {
		t.Fatalf("missing header:\n%s", got)
	}
	for _, want := range []string{"https://github.com/acme/app/pull/101", "https://github.com/acme/lib/pull/55", "Fix the login bug", "Speed up the parser"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q:\n%s", want, got)
		}
	}
	section := got[strings.Index(got, "Ready for your review"):]
	if strings.Contains(section, "pull/102") || strings.Contains(section, "Half-done refactor") {
		t.Fatalf("the draft outcome must not be listed in the review section:\n%s", section)
	}
	golden(t, "ready_for_review_100", got)
}

// TestWatchBarWarnsAtEightyPercent: pctColour's warning at 80% is colour, and
// colour can be off, so the bar's tier also carries a marker. The share is the
// ratio, not the rounded figure: 79.9% draws "(80%)" and no marker, and 80.0%
// draws the marker.
func TestWatchBarWarnsAtEightyPercent(t *testing.T) {
	project := func(pct float64) View {
		return View{
			Now: t0, Day: "2026-10-03", Mode: "enforce", Conn: Connection{Kind: ConnLive, Age: time.Second},
			Project: ProjectLine{Counted: 40 * usd, Spent: 40 * usd, Bar: Bar{Has: true, Used: 40 * usd, Cap: 50 * usd, Percent: pct}, Runs: 1},
		}
	}
	at := func(pct float64, ascii bool) string {
		return frame(project(pct), 120, 0, func(o *RenderOptions) { o.ASCII, o.Color = ascii, false })
	}
	if got := at(79.9, false); strings.Contains(got, "80% ⚠") {
		t.Fatalf("79.9%% of the cap drew the warning marker:\n%s", got)
	}
	if got := at(80, false); !strings.Contains(got, "(80% ⚠)") {
		t.Fatalf("80%% of the cap drew no warning marker:\n%s", got)
	}
	if got := at(80, true); !strings.Contains(got, "(80% !)") {
		t.Fatalf("the ascii marker is missing:\n%s", got)
	}
}

// TestWatchNarrowBarWarnsAtEightyPercent: tier 1 draws no bar, only the figure,
// and that branch marked the share through colour alone — so with colour off a
// narrow screen showed no warning at all. The figure carries the same marker
// the bar's tier writes.
func TestWatchNarrowBarWarnsAtEightyPercent(t *testing.T) {
	project := func(pct float64) View {
		return View{
			Now: t0, Day: "2026-10-03", Mode: "enforce", Conn: Connection{Kind: ConnLive, Age: time.Second},
			Project: ProjectLine{Counted: 40 * usd, Spent: 40 * usd, Bar: Bar{Has: true, Used: 40 * usd, Cap: 50 * usd, Percent: pct}, Runs: 1},
		}
	}
	at := func(pct float64, ascii bool) string {
		return frame(project(pct), 50, 0, func(o *RenderOptions) { o.ASCII, o.Color = ascii, false })
	}
	if got := at(79.9, false); strings.Contains(got, "80% ⚠") {
		t.Fatalf("79.9%% of the cap drew the warning marker:\n%s", got)
	}
	if got := at(80, false); !strings.Contains(got, "80% ⚠ of") {
		t.Fatalf("80%% of the cap drew no warning marker at 50 columns:\n%s", got)
	}
	if got := at(80, true); !strings.Contains(got, "80% ! of") {
		t.Fatalf("the ascii marker is missing at 50 columns:\n%s", got)
	}
}
