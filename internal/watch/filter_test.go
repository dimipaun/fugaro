package watch

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestFilterState: --state narrows running rows and finished rows alike, in
// both a live run and a queued one's own word, and is repeatable (a row
// matching any named state stays). A live registry row has no status, so its
// state is "running" rather than its stage.
func TestFilterState(t *testing.T) {
	v := View{Repos: []RepoBlock{
		{Slug: "a", Runs: []RunRow{
			{Run: "live", Stage: "coding"},
			{Run: "queued", Stage: "queued", Queued: true},
		}},
		{Slug: "b", Finished: []RunRow{
			{Run: "ok", Stage: "succeeded", Finished: true},
			{Run: "bad", Stage: "failed", Finished: true},
			{Run: "gone", Stage: "cancelled", Finished: true},
		}},
	}}

	got := FilterRuns(v, RunFilter{States: []string{"failed"}})
	if len(got.Repos[0].Runs) != 0 {
		t.Fatalf("a live and a queued run survived --state failed: %+v", got.Repos[0].Runs)
	}
	if len(got.Repos[1].Finished) != 1 || got.Repos[1].Finished[0].Run != "bad" {
		t.Fatalf("finished = %+v, want only bad", got.Repos[1].Finished)
	}

	got = FilterRuns(v, RunFilter{States: []string{"running", "queued"}})
	if len(got.Repos[0].Runs) != 2 {
		t.Fatalf("repeatable --state dropped a live or a queued row: %+v", got.Repos[0].Runs)
	}
	if len(got.Repos[1].Finished) != 0 {
		t.Fatalf("a finished row matched a live state: %+v", got.Repos[1].Finished)
	}

	// The zero filter keeps every row, and a filter nobody typed changes
	// nothing.
	if got := FilterRuns(v, RunFilter{}); len(got.Runs()) != 2 || len(got.Repos[1].Finished) != 3 {
		t.Fatalf("an empty RunFilter narrowed the view: %+v", got)
	}
}

// TestFilterLaunchedBy: --launched-by matches the whole recorded identity
// case-insensitively and the short form a BY cell shows, over running and
// finished rows alike.
func TestFilterLaunchedBy(t *testing.T) {
	v := View{Repos: []RepoBlock{
		{Slug: "a", Runs: []RunRow{
			{Run: "alice", LaunchedBy: "Alice@example.com"},
			{Run: "bot", LaunchedBy: "ci-runner"},
		}},
		{Slug: "b", Finished: []RunRow{
			{Run: "fin-alice", LaunchedBy: "alice@example.com", Finished: true},
			{Run: "fin-bob", LaunchedBy: "bob@example.com", Finished: true},
		}},
	}}

	got := FilterRuns(v, RunFilter{Launchers: []string{"alice"}})
	if len(got.Repos[0].Runs) != 1 || got.Repos[0].Runs[0].Run != "alice" {
		t.Fatalf("running = %+v, want the short form to match the address", got.Repos[0].Runs)
	}
	if len(got.Repos[1].Finished) != 1 || got.Repos[1].Finished[0].Run != "fin-alice" {
		t.Fatalf("finished = %+v, want fin-alice", got.Repos[1].Finished)
	}

	got = FilterRuns(v, RunFilter{Launchers: []string{"ALICE@EXAMPLE.COM", "ci-runner"}})
	if len(got.Repos[0].Runs) != 2 {
		t.Fatalf("repeatable --launched-by dropped a match: %+v", got.Repos[0].Runs)
	}
	if len(got.Repos[1].Finished) != 1 || got.Repos[1].Finished[0].Run != "fin-alice" {
		t.Fatalf("finished = %+v, want fin-alice", got.Repos[1].Finished)
	}

	// A row with no recorded launcher matches no --launched-by.
	got = FilterRuns(View{Repos: []RepoBlock{{Slug: "a", Runs: []RunRow{{Run: "none"}}}}},
		RunFilter{Launchers: []string{"alice"}})
	if len(got.Runs()) != 0 {
		t.Fatalf("a run with no launcher matched: %+v", got.Runs())
	}
}

// TestFilterRecipe: --recipe narrows running and finished rows (the finished
// row carries its recipe from its own record, F14), is repeatable, and ANDs
// with --state. The red step keeps the codex-solo rows it must drop.
func TestFilterRecipe(t *testing.T) {
	v := View{Repos: []RepoBlock{
		{Slug: "a", Runs: []RunRow{
			{Run: "mine", Recipe: "claude-solo", Stage: "coding"},
			{Run: "other", Recipe: "codex-solo", Stage: "coding"},
		}},
		{Slug: "b", Finished: []RunRow{
			{Run: "fin-mine", Recipe: "claude-solo", Stage: "succeeded", Finished: true},
			{Run: "fin-other", Recipe: "codex-solo", Stage: "failed", Finished: true},
		}},
	}}

	got := FilterRuns(v, RunFilter{Recipes: []string{"claude-solo"}})
	if len(got.Repos[0].Runs) != 1 || got.Repos[0].Runs[0].Run != "mine" {
		t.Fatalf("running = %+v, want only mine", got.Repos[0].Runs)
	}
	if len(got.Repos[1].Finished) != 1 || got.Repos[1].Finished[0].Run != "fin-mine" {
		t.Fatalf("finished = %+v, want only fin-mine (finished rows included)", got.Repos[1].Finished)
	}

	got = FilterRuns(v, RunFilter{Recipes: []string{"claude-solo", "codex-solo"}})
	if len(got.Runs()) != 2 || len(got.Repos[1].Finished) != 2 {
		t.Fatalf("repeatable --recipe narrowed: %+v", got)
	}

	// The lists are ANDed: a recipe keeps only the row whose state matches too.
	got = FilterRuns(v, RunFilter{Recipes: []string{"codex-solo"}, States: []string{"failed"}})
	if len(got.Runs()) != 0 {
		t.Fatalf("a running codex-solo row survived --state failed: %+v", got.Runs())
	}
	if len(got.Repos[1].Finished) != 1 || got.Repos[1].Finished[0].Run != "fin-other" {
		t.Fatalf("finished = %+v, want only fin-other", got.Repos[1].Finished)
	}
}

func TestFilterStricterOfAgeAndCount(t *testing.T) {
	now := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	_ = now // Apply takes no explicit "now": Age is already computed on the rows.
	var fin []RunRow
	for i := 0; i < 20; i++ { // 20 successes, one every 10 minutes
		fin = append(fin, RunRow{Run: fmt.Sprintf("r%02d", i), Finished: true, Age: time.Duration(i) * 10 * time.Minute})
	}
	v := View{Repos: []RepoBlock{{Slug: "a", Finished: fin}}}
	got, hidden := Filter{Keep: 6 * time.Hour, KeepCount: 15}.Apply(v, nil)
	if n := len(got.Repos[0].Finished); n != 15 || hidden != 5 {
		t.Fatalf("kept %d hid %d, want 15 and 5 (count is stricter)", n, hidden)
	}
	got, _ = Filter{Keep: time.Hour, KeepCount: 15}.Apply(v, nil)
	if n := len(got.Repos[0].Finished); n != 6 { // ages 0..50 min
		t.Fatalf("kept %d, want 6 (age is stricter)", n)
	}
	got, hidden = Filter{All: true, Keep: time.Hour, KeepCount: 1}.Apply(v, nil)
	if len(got.Repos[0].Finished) != 20 || hidden != 0 {
		t.Fatal("--all filtered")
	}
}

func TestFailedRunsStayUntilAcked(t *testing.T) {
	failed := RunRow{Run: "f", Finished: true, Failed: true, Age: 10 * time.Hour}
	ok := RunRow{Run: "s", Finished: true, Age: 10 * time.Hour}
	v := View{Repos: []RepoBlock{{Slug: "a", Finished: []RunRow{failed, ok}}}}
	f := Filter{Keep: 6 * time.Hour, KeepCount: 15, FailedKeep: 24 * time.Hour}
	got, _ := f.Apply(v, func(string, string) bool { return false })
	if len(got.Repos[0].Finished) != 1 || got.Repos[0].Finished[0].Run != "f" {
		t.Fatalf("got %+v, want only the failure", got.Repos[0].Finished)
	}
	got, _ = f.Apply(v, func(_, run string) bool { return run == "f" })
	if len(got.Repos[0].Finished) != 0 {
		t.Fatal("an acknowledged failure stayed")
	}
}

// An acknowledgement dismisses any finished run, not only a failure (owner
// spec 2026-10-22, item 4): x means "I have seen this one", and it is the
// same local, per-viewer record the failures have always used. Mutation
// caught: consulting the ack set only in the failure branch.
func TestAckDismissesAnyFinishedRun(t *testing.T) {
	v := View{Repos: []RepoBlock{{Slug: "a", Finished: []RunRow{
		{Run: "ok-young", Finished: true, Age: time.Minute},
		{Run: "ok-acked", Finished: true, Age: time.Minute},
		{Run: "bad-acked", Finished: true, Failed: true, Age: time.Minute},
	}}}}
	f := Filter{Keep: time.Hour, KeepCount: 15, FailedKeep: time.Hour}
	got, hidden := f.Apply(v, func(_, run string) bool { return strings.HasSuffix(run, "acked") })
	if len(got.Repos[0].Finished) != 1 || got.Repos[0].Finished[0].Run != "ok-young" {
		t.Fatalf("got %+v, want only the run nobody dismissed", got.Repos[0].Finished)
	}
	if hidden != 2 {
		t.Fatalf("hidden = %d, want both dismissed runs", hidden)
	}
}

// --keep reaches every finished row, not only a success (0.10.2 fix of
// #950): a person who widens the window wants to see the failures and the
// halted runs too, and raising it must never make a failure less visible
// than a success of the same age. Mutation caught: a failure branch that
// reads the 3-minute FailedKeep floor instead of the widened window — the
// bug this test was written red for (a 10m-old failure vanished under
// --keep 24h while a 10m-old success stayed).
func TestKeepWindowAppliesToEveryStatus(t *testing.T) {
	for _, tc := range []struct {
		status string
		failed bool
		age    time.Duration
	}{
		{"success", false, time.Minute},
		{"success", false, 10 * time.Minute},
		{"success", false, 2 * time.Hour},
		{"failed", true, time.Minute},
		{"failed", true, 10 * time.Minute},
		{"failed", true, 2 * time.Hour},
		{"halted", true, time.Minute},
		{"halted", true, 10 * time.Minute},
		{"halted", true, 2 * time.Hour},
	} {
		t.Run(tc.status+"/"+tc.age.String(), func(t *testing.T) {
			r := RunRow{Run: "r1", Finished: true, Failed: tc.failed, Age: tc.age}
			if tc.status == "halted" {
				r.Halted = "budget"
			}
			v := View{Repos: []RepoBlock{{Slug: "a", Finished: []RunRow{r}}}}
			f := Filter{Keep: 24 * time.Hour, KeepCount: 15, FailedKeep: FinishedKeep}
			got, hidden := f.Apply(v, nil)
			if len(got.Repos[0].Finished) != 1 || hidden != 0 {
				t.Fatalf("--keep 24h hid the %s run %v old: kept %+v, hidden %d",
					tc.status, tc.age, got.Repos[0].Finished, hidden)
			}
		})
	}
}

// --keep-count counts a failed row like any other finished row (0.10.2):
// with --keep-count 1 only the newest finished row stays, whatever its
// status, so a fresh failure displaces an older success and an older failure
// is displaced by a fresh success. Mutation caught: a failure branch that
// skips the count, which would keep every failure in the window however many
// successes --keep-count allows.
func TestKeepCountAppliesToFailures(t *testing.T) {
	f := Filter{Keep: 24 * time.Hour, KeepCount: 1, FailedKeep: FinishedKeep}
	fresh := View{Repos: []RepoBlock{{Slug: "a", Finished: []RunRow{
		{Run: "failed-now", Finished: true, Failed: true, Age: time.Minute},
		{Run: "ok-earlier", Finished: true, Age: 2 * time.Minute},
	}}}}
	got, hidden := f.Apply(fresh, nil)
	if len(got.Repos[0].Finished) != 1 || got.Repos[0].Finished[0].Run != "failed-now" || hidden != 1 {
		t.Fatalf("--keep-count 1 over a fresh failure: kept %+v, hidden %d, want only failed-now",
			got.Repos[0].Finished, hidden)
	}
	old := View{Repos: []RepoBlock{{Slug: "a", Finished: []RunRow{
		{Run: "ok-now", Finished: true, Age: time.Minute},
		{Run: "failed-earlier", Finished: true, Failed: true, Age: 2 * time.Minute},
	}}}}
	got, hidden = f.Apply(old, nil)
	if len(got.Repos[0].Finished) != 1 || got.Repos[0].Finished[0].Run != "ok-now" || hidden != 1 {
		t.Fatalf("--keep-count 1 over an older failure: kept %+v, hidden %d, want only ok-now",
			got.Repos[0].Finished, hidden)
	}
}

// FailedKeep's edge is the same strict "younger than" boundary as the
// success rule's Keep (docs/generic-tool/spec.md §10.3, docs/plans/...
// Task 6): a failure exactly 24h old, or older, is hidden; one younger is
// kept. TestFailedRunsStayUntilAcked only exercises 10h, well inside the
// window either way, so it cannot tell a strict `<` from a `<=`.
func TestFailedKeepBoundaryIsStrictlyYoungerThan(t *testing.T) {
	f := Filter{Keep: 6 * time.Hour, KeepCount: 15, FailedKeep: 24 * time.Hour}
	v := View{Repos: []RepoBlock{{Slug: "a", Finished: []RunRow{
		{Run: "old", Finished: true, Failed: true, Age: 30 * time.Hour},
		{Run: "at-edge", Finished: true, Failed: true, Age: 24 * time.Hour},
		{Run: "young", Finished: true, Failed: true, Age: 23 * time.Hour},
	}}}}
	got, hidden := f.Apply(v, nil)
	if len(got.Repos[0].Finished) != 1 || got.Repos[0].Finished[0].Run != "young" {
		t.Fatalf("got %+v, want only the 23h-old failure", got.Repos[0].Finished)
	}
	if hidden != 2 {
		t.Fatalf("hidden = %d, want 2 (the 30h and the exactly-24h failures)", hidden)
	}
}

// All bypasses both the age check and the ack check for a failure, not just
// one of them: an old, unacknowledged failure and a young, acknowledged one
// must both reappear under --all.
func TestAllBypassesBothFailureRules(t *testing.T) {
	f := Filter{All: true, Keep: 6 * time.Hour, KeepCount: 15, FailedKeep: 24 * time.Hour}
	v := View{Repos: []RepoBlock{{Slug: "a", Finished: []RunRow{
		{Run: "old", Finished: true, Failed: true, Age: 100 * time.Hour},
		{Run: "acked", Finished: true, Failed: true, Age: time.Hour},
	}}}}
	got, hidden := f.Apply(v, func(_, run string) bool { return run == "acked" })
	if len(got.Repos[0].Finished) != 2 || hidden != 0 {
		t.Fatalf("got %+v hidden %d, want both failures kept under --all", got.Repos[0].Finished, hidden)
	}
}

// ReadyForReview lists only "ready" rows, across repositories, newest first;
// a "draft" outcome (passed review on a draft whose test failed, design
// generic-tool §10.1) never appears there even though it is still a
// finished row.
func TestReadyForReviewListsReadyNewestFirst(t *testing.T) {
	v := View{Repos: []RepoBlock{
		{Slug: "a", Finished: []RunRow{
			{Run: "old", Outcome: "ready", StartedAt: 1000, PRURL: "https://github.com/acme/app/pull/1"},
			{Run: "draft", Outcome: "draft", StartedAt: 3000, PRURL: "https://github.com/acme/app/pull/2"},
		}},
		{Slug: "b", Finished: []RunRow{
			{Run: "new", Outcome: "ready", StartedAt: 2000, PRURL: "https://github.com/acme/lib/pull/9"},
		}},
	}}
	got := ReadyForReview(v)
	if len(got) != 2 || got[0].Run != "new" || got[1].Run != "old" {
		t.Fatalf("got %+v, want new then old (draft excluded)", got)
	}
}

// A block created only to show finished rows (no running or queued run, no
// spend, no kill switch) disappears once every finished row it showed is
// filtered out, the way Build never shows an empty block today.
func TestDropEmptyMergedBlockOnceFilteredAway(t *testing.T) {
	v := View{Repos: []RepoBlock{
		{Slug: "a", Finished: []RunRow{{Run: "old", Age: 48 * time.Hour}}},
		{Slug: "b", Runs: []RunRow{{Run: "live"}}, Finished: []RunRow{{Run: "old2", Age: 48 * time.Hour}}},
	}}
	got, _ := Filter{Keep: 6 * time.Hour, KeepCount: 15, FailedKeep: 24 * time.Hour}.Apply(v, nil)
	got = DropEmptyFinishedBlocks(got)
	if len(got.Repos) != 1 || got.Repos[0].Slug != "b" {
		t.Fatalf("got %+v, want only the block that still has a live run", got.Repos)
	}
}

// A block with no runs, no spend and no kill switch is still kept when a
// finished row of its own survived the filter: len(b.Finished) > 0 is its
// own, independent reason to keep a block, not merely incidental to one of
// the others DropEmptyFinishedBlocks also checks.
func TestDropEmptyFinishedBlocksKeepsABlockWithSurvivingFinished(t *testing.T) {
	v := View{Repos: []RepoBlock{{Slug: "a", Finished: []RunRow{{Run: "recent", Age: time.Minute}}}}}
	got := DropEmptyFinishedBlocks(v)
	if len(got.Repos) != 1 || len(got.Repos[0].Finished) != 1 {
		t.Fatalf("got %+v, want the block kept for its surviving finished row", got.Repos)
	}
}

// TestFilterMine: a person's rows are those launched under any of their names,
// whatever the case, and a row nobody is named on is kept. A live row names its
// launcher in the registry entry (Requester) before any launch.json is read.
func TestFilterMine(t *testing.T) {
	v := View{Repos: []RepoBlock{{Slug: "a", Runs: []RunRow{
		{Run: "cfg", Requester: "Sam@Example.com"},
		{Run: "login", LaunchedBy: "sam@corp.example"},
		{Run: "nobody"},
		{Run: "alex", Requester: "alex@example.com"},
		{Run: "sam-elsewhere", LaunchedBy: "sam@other.example"},
	}, Finished: []RunRow{
		{Run: "fin-alex", LaunchedBy: "alex@example.com", Finished: true},
		{Run: "fin-sam", Requester: "sam@example.com", Finished: true},
	}}}}
	f := RunFilter{Mine: []string{"sam@example.com", "sam@corp.example"}}
	if f.Empty() {
		t.Fatal("a filter with Mine reads as empty")
	}
	var got []string
	for _, b := range FilterRuns(v, f).Repos {
		for _, r := range append(append([]RunRow{}, b.Runs...), b.Finished...) {
			got = append(got, r.Run)
		}
	}
	if want := []string{"cfg", "login", "nobody", "fin-sam"}; !slices.Equal(got, want) {
		t.Fatalf("kept %v, want %v", got, want)
	}
}

func TestRunningCount(t *testing.T) {
	alex, sam := "alex@example.com", "sam@example.com"
	v := View{Repos: []RepoBlock{
		{Slug: "a", Runs: []RunRow{{Requester: sam}, {Requester: alex}, {Requester: alex}, {Requester: alex, Queued: true}}},
		{Slug: "b", Runs: []RunRow{{Requester: sam}, {Requester: alex}}, Finished: []RunRow{{LaunchedBy: alex, Finished: true}}},
	}}
	if running, others := RunningCount(v, []string{sam}); running != 5 || others != 3 {
		t.Fatalf("RunningCount = %d, %d, want 5, 3", running, others)
	}
	if running, others := RunningCount(v, nil); running != 5 || others != 0 {
		t.Fatalf("RunningCount with nobody known = %d, %d, want 5, 0", running, others)
	}
}

// TestLiveRequesterStaysOutOfJSON: the screen reads a live run's launcher from
// its registry entry, and the feed's documents do not change for it.
func TestLiveRequesterStaysOutOfJSON(t *testing.T) {
	s := NewState()
	put(t, s, SrcAgents, "/", `{"r":{"a":{"repo":"r","requestedBy":"x@example.com","startedAt":1,"updatedAt":1}}}`, t0)
	v := Build(s, t0, Config{})
	if runs := v.Runs(); len(runs) != 1 || runs[0].Requester != "x@example.com" {
		t.Fatalf("runs = %+v", runs)
	}
	doc, err := json.Marshal(BuildJSON("p", v))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(doc), "x@example.com") {
		t.Fatalf("the requester reached the feed: %s", doc)
	}
}
