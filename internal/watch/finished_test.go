package watch

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

func TestMergeFinishedAddsRowsBelowRunning(t *testing.T) {
	now := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	v := View{Repos: []RepoBlock{{Slug: "o-r", Runs: []RunRow{{Run: "r-live", StartedAt: now.Add(-time.Minute).UnixMilli()}}}}}
	fin := []FinishedRun{
		{Run: "r-old", Slug: "o-r", Status: "succeeded", Outcome: "ready", PRURL: "https://github.com/o/r/pull/7", PRNumber: 7, FinishedAt: now.Add(-2 * time.Hour)},
		{Run: "r-new", Slug: "o-r", Status: "failed", Outcome: "draft", FinishedAt: now.Add(-time.Hour)},
		{Run: "r-live", Slug: "o-r", Status: "succeeded", FinishedAt: now}, // still live in /agents: skipped
	}
	got := MergeFinished(v, Config{}, fin, now)
	b := got.Repos[0]
	if len(b.Runs) != 1 || len(b.Finished) != 2 {
		t.Fatalf("runs %d finished %d", len(b.Runs), len(b.Finished))
	}
	if b.Finished[0].Run != "r-new" || !b.Finished[0].Failed || b.Finished[1].PRURL != "https://github.com/o/r/pull/7" {
		t.Fatalf("finished rows = %+v", b.Finished)
	}
}

// A finished-only repository (no live run, spend or kill switch of its own)
// gets its name from the local config, exactly as MergeQueued's equivalent
// path does (TestMergeQueuedCreatesRepoBlock), and is sorted into place
// among the other blocks (lessRepoBlock), not merely appended.
func TestMergeFinishedCreatesNamedRepoBlockInSortedOrder(t *testing.T) {
	v := fixture() // acme__lib (killed), acme__app, acme__docs, in that order
	fin := []FinishedRun{{Run: "r-new1", Slug: "acme__aaa", Status: "succeeded", FinishedAt: t0.Add(-time.Hour)}}
	got := MergeFinished(v, Config{RepoNames: map[string]string{"acme__aaa": "acme/aaa"}}, fin, t0)

	var names []string
	for _, b := range got.Repos {
		names = append(names, b.Slug)
	}
	// Blocks keep a stable order by name, not spend (design generic-tool
	// G23): killed first, then "acme/aaa" before "acme/app" before "acme/docs".
	want := []string{"acme__lib", "acme__aaa", "acme__app", "acme__docs"}
	if !slices.Equal(names, want) {
		t.Fatalf("repo order = %v, want %v", names, want)
	}
	var nb *RepoBlock
	for i := range got.Repos {
		if got.Repos[i].Slug == "acme__aaa" {
			nb = &got.Repos[i]
		}
	}
	if nb == nil || nb.Name != "acme/aaa" || len(nb.Finished) != 1 {
		t.Fatalf("block = %+v", nb)
	}
}

// Failed matches the design's definition (generic-tool §10.3): failed,
// halted and infra_error are failures; succeeded, cancelled and unreviewed
// are not — an unreviewed run reached the end of its loop like a succeeded
// one, with a draft to read instead of a verdict (spec §8.4, D996).
func TestFinishedRowFailedMatchesDesignStatuses(t *testing.T) {
	now := time.Now()
	want := map[string]bool{
		"succeeded": false, "cancelled": false, "unreviewed": false,
		"failed": true, "halted": true, "infra_error": true,
	}
	for status, wantFailed := range want {
		f := FinishedRun{Run: "r1", Slug: "o-r", Status: status, FinishedAt: now}
		if row := finishedRow(f, now); row.Failed != wantFailed {
			t.Fatalf("status %q: Failed = %v, want %v", status, row.Failed, wantFailed)
		}
	}
}

// An unreviewed run is not a failure (spec §8.4, D996): nothing failed in it
// — its tests passed and it pushed the pull request it left a draft — and
// nothing read it either. The naive widening of isFailure's case list to every
// status the runstore spells is what this pins against: a watcher must read
// `unreviewed` as a draft to look at, never as an outage.
func TestWatchDoesNotCallAnUnreviewedRunAFailure(t *testing.T) {
	now := time.Now()
	f := FinishedRun{Run: "r1", Slug: "o-r", Status: string(runstore.StatusUnreviewed), Outcome: string(runstore.OutcomeDraft), FinishedAt: now}
	if isFailure(f.Status) {
		t.Fatalf("isFailure(%q) = true, want false: nothing failed in an unreviewed run", f.Status)
	}
	if row := finishedRow(f, now); row.Failed {
		t.Fatalf("the row flags an unreviewed run as a failure: %+v", row)
	}
}

// A finished row's status is the runstore word itself, never blank and never a
// word of watch's own (spec §8.4), so a watcher reads `unreviewed` where the
// record says it — the row is how the value reaches the screen the moment no
// client knows the word yet (E2).
func TestFinishedRowCarriesTheStatusWord(t *testing.T) {
	now := time.Now()
	f := FinishedRun{Run: "r1", Slug: "o-r", Status: string(runstore.StatusUnreviewed), FinishedAt: now}
	if row := finishedRow(f, now); row.Stage != string(runstore.StatusUnreviewed) {
		t.Fatalf("row.Stage = %q, want %q", row.Stage, runstore.StatusUnreviewed)
	}
	// The whole vocabulary travels the same way: a status watch invented a
	// word for, or dropped, would be a reader disagreeing with the record.
	for _, s := range runstore.Statuses {
		f := FinishedRun{Run: "r1", Slug: "o-r", Status: string(s), FinishedAt: now}
		if row := finishedRow(f, now); row.Stage != string(s) {
			t.Fatalf("status %q: row.Stage = %q, want the word itself", s, row.Stage)
		}
	}
}

// A hostile title (an escape sequence and a bidi override, neither ours to
// trust: result.json's title comes from the bucket) never reaches the row
// with its escape or override byte intact; the plain text around it stays.
func TestFinishedRowSanitisesHostileTitle(t *testing.T) {
	f := FinishedRun{Run: "r1", Slug: "o-r", Title: "pwned\x1b]0;x\a‮evil", Status: "succeeded", FinishedAt: time.Now()}
	row := finishedRow(f, time.Now())
	for _, bad := range []string{"\x1b", "\a", "‮"} {
		if strings.Contains(row.Title, bad) {
			t.Fatalf("title leaked a hostile byte: %q", row.Title)
		}
	}
	if !strings.Contains(row.Title, "pwned") || !strings.Contains(row.Title, "evil") {
		t.Fatalf("the plain text around the hostile bytes must survive: %q", row.Title)
	}
}

// finishedRow's PRURL goes through cleanURL, the same as the live-run path
// (TestRunRowPRURLAndDeadline): a non-https PRURL from a finished run's
// result.json (bucket text, no less untrusted than the registry's) must
// never reach the row raw.
func TestFinishedRowPRURLGoesThroughCleanURL(t *testing.T) {
	f := FinishedRun{Run: "r1", Slug: "o-r", Status: "succeeded", PRURL: "javascript:alert(1)", FinishedAt: time.Now()}
	if row := finishedRow(f, time.Now()); row.PRURL != "" {
		t.Fatalf("hostile PRURL kept: %q", row.PRURL)
	}
}

// cleanURL refuses anything but a short https:// URL: neither a
// javascript: URL nor an https URL over 200 bytes is ever shown.
func TestCleanURLRefusesNonHTTPSAndOverlongURL(t *testing.T) {
	for _, u := range []string{"javascript:alert(1)", "https://" + strings.Repeat("a", 200)} {
		if got := cleanURL(u); got != "" {
			t.Fatalf("cleanURL(%q) = %q, want refused", u, got)
		}
	}
}

// A finished row carries its recipe from the run's own record (finishedResult
// stamps it from runview.Join, the same read that gives a queued row its own),
// so --recipe narrows finished rows in production and not only over a
// hand-built RunRow. Mutation caught: finishedRow dropping the recipe, which
// would leave RunRow.Recipe "" for every finished row and --recipe matching
// none of them.
func TestFinishedRowCarriesTheRecipe(t *testing.T) {
	now := time.Now()
	row := finishedRow(FinishedRun{Run: "r1", Slug: "o-r", Status: "succeeded", Recipe: "claude-solo", FinishedAt: now}, now)
	if row.Recipe != "claude-solo" {
		t.Fatalf("row.Recipe = %q, want the record's recipe", row.Recipe)
	}
	v := View{Repos: []RepoBlock{{Slug: "o-r", Finished: []RunRow{row}}}}
	if got := FilterRuns(v, RunFilter{Recipes: []string{"claude-solo"}}); len(got.Repos[0].Finished) != 1 {
		t.Fatalf("--recipe dropped a finished row carrying its recipe: %+v", got.Repos[0].Finished)
	}
	if got := FilterRuns(v, RunFilter{Recipes: []string{"codex-solo"}}); len(got.Repos[0].Finished) != 0 {
		t.Fatalf("--recipe kept a finished row of another recipe: %+v", got.Repos[0].Finished)
	}
}

// A finished run's whole id is on neither human surface: its row names the
// run in the short form every other row shows (owner request 2026-10-24), a
// finished row is a one-liner that cannot be expanded, and the plain frame
// prints the same form (spec.md §1). The commands that take a run argument
// still take a whole id, so the whole id — which the branch, the PR and the run
// record carry — stays reachable in `--json` and in `runs ls`'s
// `<slug>/<full id>`, never on this screen (design generic-tool §10.3). A short fixture id would pass either way, so
// this pins a real one, where task.ShortRun drops the stamp.
func TestFinishedWholeRunIDIsOnlyInJSON(t *testing.T) {
	const full = "20261023-021512-abcd"
	v := fixture()
	v = MergeFinished(v, Config{}, []FinishedRun{
		{Run: full, Slug: "acme__app", Title: "Fix the login bug", Status: "succeeded",
			FinishedAt: t0.Add(-time.Minute)},
	}, t0)
	sel := Cursor{Slug: "acme__app", Run: full}
	got := frame(v, 120, 0, func(o *RenderOptions) {
		o.Selected, o.Expanded = sel, map[Cursor]bool{sel: true}
	})
	if strings.Contains(got, full) {
		t.Fatalf("the screen shows the whole id for a finished run:\n%s", got)
	}
	if !strings.Contains(got, task.ShortRun(full)) {
		t.Fatalf("the screen lost the finished run's short id:\n%s", got)
	}
	if strings.Contains(got, "    run ") {
		t.Fatalf("a finished row drew a detail, so the whole id would be reachable there instead:\n%s", got)
	}
	var b strings.Builder
	if err := RenderPlain(&b, "aurora", v, nil, PlainOptions{ASCII: true}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), full) {
		t.Fatalf("--plain prints the finished run's whole id:\n%s", b.String())
	}
	if !strings.Contains(b.String(), task.ShortRun(full)) {
		t.Fatalf("--plain lost the finished run's short id:\n%s", b.String())
	}
	fin := BuildJSON("aurora", v).Finished
	if len(fin) != 1 || fin[0].Run != full {
		t.Fatalf("--json's finished runs = %+v, want one row with the whole id %q", fin, full)
	}
}

// A finished run's age is never negative, even if its FinishedAt is after
// now (clock skew between the writer and the reader).
func TestFinishedRowAgeNeverNegative(t *testing.T) {
	now := time.Now()
	f := FinishedRun{Run: "r1", Slug: "o-r", Status: "succeeded", FinishedAt: now.Add(time.Hour)}
	if row := finishedRow(f, now); row.Age != 0 {
		t.Fatalf("age = %s, want 0 (never negative)", row.Age)
	}
}
