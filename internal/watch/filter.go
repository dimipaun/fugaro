package watch

import (
	"cmp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
)

// FinishedKeep is how long a finished run stays listed by default: three
// minutes (owner spec 2026-10-22, item 3). A run that has finished is noise
// once the person watching has seen how it went, so it leaves the list by
// itself — succeeded, failed and cancelled alike — and the x key dismisses
// one at once. a (--all) shows the ones the window or a dismissal took away
// again.
const FinishedKeep = 3 * time.Minute

// Filter hides finished rows that nobody needs to see any more (design
// generic-tool §10.3): the dashboard stays about what needs attention, not
// every run that ever happened. The zero Filter hides everything, so every
// caller sets Keep, KeepCount and FailedKeep.
type Filter struct {
	All       bool
	Keep      time.Duration // FinishedKeep (3m); --keep widens it
	KeepCount int           // default 15
	// FailedKeep is a FLOOR under a failed row's window, not a flag: a
	// failure is the row a person most needs to see, so it is never kept for
	// shorter than a success of the same age. --keep raises a failure's
	// window with a success's — the 0.10.2 fix of #950, where a fixed 3m
	// here made `watch --keep 24h` show a 10m-old success and hide a 10m-old
	// failure (raising the window made a failure LESS visible). A caller
	// that has no floor of its own passes FinishedKeep.
	FailedKeep time.Duration
}

// window is how long a finished row stays shown: --keep, except that a
// failed row keeps the wider of --keep and FailedKeep.
func (f Filter) window(r RunRow) time.Duration {
	if r.Failed && f.FailedKeep > f.Keep {
		return f.FailedKeep
	}
	return f.Keep
}

// Apply hides v's finished rows per f and returns the result and how many it
// hid. A dismissed run is hidden whatever its status — x means "I have seen
// this one" (owner spec 2026-10-22, item 4). Every other finished row,
// whatever its status, is kept while it is younger than its window (window:
// --keep, never shorter for a failure than for a success) and fewer than
// KeepCount finished rows have been kept before it; rows arrive newest
// first, so KeepCount keeps the newest ones and a failure is displaced by a
// newer row exactly as a success is (0.10.2 fix of #950: --keep and
// --keep-count reach failed rows too). All bypasses every rule. acked may be
// nil (nothing is dismissed).
func (f Filter) Apply(v View, acked func(slug, run string) bool) (View, int) {
	if acked == nil {
		acked = func(string, string) bool { return false }
	}
	hidden := 0
	repos := make([]RepoBlock, len(v.Repos))
	copy(repos, v.Repos)
	for i, b := range repos {
		if len(b.Finished) == 0 {
			continue
		}
		var kept []RunRow
		shown := 0 // finished rows kept so far in this block, failures included
		for _, r := range b.Finished {
			if f.All {
				kept = append(kept, r)
				continue
			}
			keep := !acked(b.Slug, r.Run) && r.Age < f.window(r) && shown < f.KeepCount
			if !keep {
				hidden++
				continue
			}
			shown++
			kept = append(kept, r)
		}
		repos[i].Finished = kept
	}
	v.Repos = repos
	return v, hidden
}

// ReadyForReview lists every finished row across v whose Outcome is "ready"
// (a senior ship and a verified passing test, design generic-tool §10.1),
// newest first. A "draft" outcome (passed review on a draft whose test
// failed) is never listed here.
func ReadyForReview(v View) []RunRow {
	var out []RunRow
	for _, b := range v.Repos {
		for _, r := range b.Finished {
			if r.Outcome == "ready" {
				out = append(out, r)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt > out[j].StartedAt })
	return out
}

// DropEmptyFinishedBlocks removes a block that MergeFinished (or
// MergeQueued) created solely to show finished or queued rows once the
// filter has hidden the last one: Build itself never shows a block with no
// runs, no spend, no kill switch and no hold, so a block left with nothing after
// filtering should not linger either.
func DropEmptyFinishedBlocks(v View) View {
	var keep []RepoBlock
	for _, b := range v.Repos {
		if len(b.Runs) > 0 || len(b.Finished) > 0 || b.Counted != 0 || b.Spent != 0 || b.Notional != 0 || b.Kill.On || v.repoHold(b) != nil {
			keep = append(keep, b)
		}
	}
	v.Repos = keep
	return v
}

// RunStates is the closed vocabulary --state accepts, sorted: a finished row's
// runstore status, plus "running" for a live row and "queued" for one the runs
// bucket alone knows. It is the same runstore vocabulary `fugaro runs ls
// --state` names, read from the row rather than from a record: a live registry
// row has no status yet, so it reads "running" instead of its stage name.
var RunStates = []string{
	string(runstore.StatusCancelled),
	string(runstore.StatusFailed),
	string(runstore.StatusHalted),
	string(runstore.StatusInfraError),
	string(runstore.StatusPaused),
	"queued",
	string(runstore.StatusRunning),
	string(runstore.StatusSucceeded),
	string(runstore.StatusUnreviewed),
}

// State is the word `watch --state` matches on a row (D3706): a finished or
// queued row's own Stage, which for the one is its runstore status and for the
// other "queued" (or "failed" when runview gave the launch up), and "running"
// for a row whose registry entry exists -- its Stage there is the stage name,
// not a state. A live row Build marked Halted reads "halted" too, the word its
// ending record will carry.
func (r RunRow) State() string {
	if r.Finished || r.Queued {
		return r.Stage
	}
	if r.Halted != "" {
		return string(runstore.StatusHalted)
	}
	return string(runstore.StatusRunning)
}

// RunFilter narrows which runs a view shows by state, launcher and recipe --
// the axes `fugaro watch --state`, --launched-by and --recipe name (D3706).
// Each list is repeatable: a run matches a list when it matches any one of its
// members, and every non-empty list must match, so the flags are ANDed with
// each other and with --repo. The zero RunFilter keeps every run.
type RunFilter struct {
	States    []string
	Launchers []string
	Recipes   []string
	// Mine is every name of the person watching: rows other people launched are
	// dropped, and a row that names nobody is kept.
	Mine []string
}

// Matches reports whether r is one the filter keeps.
func (f RunFilter) Matches(r RunRow) bool {
	return IsMine(f.Mine, launcherOf(r)) && f.matches(r.State(), r.Recipe, r.LaunchedBy)
}

// MatchesRow reports whether r, a row of a degraded listing, is one the filter
// keeps: the same state, launcher and recipe axes Matches applies to watch's
// own rows, read over the fields runview.Row carries (its Status is the state
// word). It is the one place the degraded mode reads a row's launcher, and it
// reads it for the same thing the rest of the filter does -- which rows a
// person asked to see -- so the display-only launcher permission stays here,
// with the filter, and not in internal/cli.
func (f RunFilter) MatchesRow(r runview.Row) bool {
	return IsMine(f.Mine, cmp.Or(r.LaunchedBy, r.RequestedBy)) && f.matches(string(r.Status), r.Recipe, r.LaunchedBy)
}

// launcherOf is who launched r: its launch.json's word, else the one its
// registry entry or its task names.
func launcherOf(r RunRow) string { return cmp.Or(r.LaunchedBy, r.Requester) }

// IsMine reports whether by is one of names. With no names, or nobody recorded,
// it is true: what cannot be told apart is shown.
func IsMine(names []string, by string) bool {
	return len(names) == 0 || by == "" || slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, by) })
}

// RunningCount is how many runs of v are running, and how many of those
// somebody other than names launched.
func RunningCount(v View, names []string) (running, others int) {
	for _, r := range v.Runs() {
		if r.Queued || r.Finished {
			continue
		}
		running++
		if !IsMine(names, launcherOf(r)) {
			others++
		}
	}
	return running, others
}

// matches is the three axes over a state word, recipe and recorded launcher.
func (f RunFilter) matches(state, recipe, launchedBy string) bool {
	if len(f.States) > 0 && !slices.Contains(f.States, state) {
		return false
	}
	if len(f.Launchers) > 0 && !launcherMatches(f.Launchers, launchedBy) {
		return false
	}
	if len(f.Recipes) > 0 && !slices.Contains(f.Recipes, recipe) {
		return false
	}
	return true
}

// Empty reports whether the filter keeps every run.
func (f RunFilter) Empty() bool {
	return len(f.States) == 0 && len(f.Launchers) == 0 && len(f.Recipes) == 0 && len(f.Mine) == 0
}

// launcherMatches reports whether by, a row's recorded launcher, matches one of
// want. It compares case-insensitively and accepts the short form a BY cell
// shows beside the whole recorded value (runview.LauncherShort), so a person
// who types the local part of an address narrows to that launcher too.
func launcherMatches(want []string, by string) bool {
	if by == "" {
		return false
	}
	short := runview.LauncherShort(by)
	for _, w := range want {
		if strings.EqualFold(w, by) || (short != "" && strings.EqualFold(w, short)) {
			return true
		}
	}
	return false
}

// FilterRuns narrows v to the rows f keeps, in both the running runs and the
// finished rows of every repository block. A block left with neither keeps its
// spend, kill switch and figures: the budget it accounts for did not change
// (the project line is the whole project's either way), so the flat views
// still draw its meter and the --json document still carries its repos[].
func FilterRuns(v View, f RunFilter) View {
	if f.Empty() {
		return v
	}
	repos := make([]RepoBlock, len(v.Repos))
	copy(repos, v.Repos)
	for i := range repos {
		repos[i].Runs = keepRuns(repos[i].Runs, f)
		repos[i].Finished = keepRuns(repos[i].Finished, f)
	}
	v.Repos = repos
	return v
}

// keepRuns is the rows of runs f keeps, in order, sharing no backing array
// with runs so a caller's view is not mutated through the copy.
func keepRuns(runs []RunRow, f RunFilter) []RunRow {
	var kept []RunRow
	for _, r := range runs {
		if f.Matches(r) {
			kept = append(kept, r)
		}
	}
	return kept
}
