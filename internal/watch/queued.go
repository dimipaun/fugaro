package watch

import (
	"sort"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// QueuedStuckAfter is how long a queued run may go since its launch claim
// without a registry entry showing up before watch flags it "not started
// after N min". It is runstore.ClaimTTL on purpose: past ClaimTTL, runview
// (and so fugaro runs ls) gives the launch claim up (unlaunched), and watch
// keeps showing exactly those runs, flagged Stale, as stuck queued rows
// within its lookback (design docs/watch-queued/spec.md §3).
const QueuedStuckAfter = 10 * time.Minute

// QueuedRun is a run known only from the runs bucket: a launch claim or a
// launch.json exists, but no registry entry has appeared under /agents yet,
// so nothing about its progress is known (design docs/watch-queued/spec.md).
type QueuedRun struct {
	// Run and Slug are the run id and the repository slug, in the runs
	// bucket's own (unescaped) form; MergeQueued converts them to the wire
	// keys a View's repository blocks use.
	Run, Slug string
	// Title is the run's own job title, from the one place every surface
	// reads it (task.Spec.TitleLine): the launcher's fugaro run --title,
	// else the task prompt's first line. "" when task.json did not parse.
	Title string
	// Workflow, Recipe and RequestedBy are read from task.json, when it
	// parses; each is "" when not known.
	Workflow, Recipe, RequestedBy string
	// LaunchedBy is who started the run, as its launch.json recorded it (""
	// when there is no launch.json, or the one there recorded no launcher).
	LaunchedBy string
	// LaunchedAt is when the run entered its claimed or launched state: the
	// claim's or launch.json's own timestamp, else the run id's mint time.
	LaunchedAt time.Time
	// Stale means runview has given the launch up: a claim past
	// runstore.ClaimTTL with no launch.json, so the row is stuck whatever its
	// age says.
	Stale bool
	// Reason is the verdict runview gave the launch when it gave it up: set
	// for a launch.json past runstore.ClaimTTL with no record -- a run whose
	// runner died on its way up, runview.ReasonEndedBeforeStarted -- and ""
	// for a run still waiting. A row that carries one reads `failed` rather
	// than `queued`, the same verdict `fugaro runs ls` derives from the
	// execution this scan never opens, and keeps the queued window, where a
	// person sees it, rather than a finished row's short one. It stays a
	// queued row to every reader otherwise: Queued still says the runs bucket
	// alone knows this run, and a dead run is nothing else.
	Reason string
}

// queuedRow is q as a RunRow, aged as of now.
func queuedRow(q QueuedRun, now time.Time) RunRow {
	age := max(now.Sub(q.LaunchedAt), 0)
	// The run's own title, when task.json gave one; else the workflow, which
	// is all a queued row ever had to name (the requester, failing that).
	title := q.Title
	if title == "" {
		title = q.Workflow
	}
	if title == "" {
		title = q.RequestedBy
	}
	row := RunRow{
		Run: clean(q.Run), Slug: budget.Key(q.Slug),
		Title: dash(title), Stage: "queued", Round: "-", Verify: "-", Models: "-",
		// A queued run has no registry entry yet, so it has no mode either:
		// the same "-" every other absent value on this row shows. Source goes
		// with them: the routing table's answer is written by the run into that
		// entry, so a row without one has nothing to report either -- and the
		// detail prints it, where an empty string would be a blank line rather
		// than the "-" the rest of the row shows.
		Mode: "-", From: "-", Source: "-",
		Recipe: clean(q.Recipe), Workflow: clean(q.Workflow), RequestedBy: clean(q.RequestedBy), Requester: clean(q.RequestedBy),
		LaunchedBy: safetext.Field(q.LaunchedBy),
		Age:        age, HasAge: true,
		// Queued is set whatever the verdict: this row came from the runs
		// bucket and no registry entry exists for it, which is all Queued
		// says and all it ever said. A dead run is not a live one, and the
		// two facts that tell those apart are Failed and Reason below.
		Queued: true,
		// A run nothing is waiting for is not "stuck": it is over.
		Stuck:     q.Reason == "" && (q.Stale || age > QueuedStuckAfter),
		Failed:    q.Reason != "",
		Reason:    clean(q.Reason),
		StartedAt: q.LaunchedAt.UnixMilli(),
	}
	// A run whose runner never started reads `failed`, not `queued`: it is not
	// waiting for anything, and the STAGE word is where the difference shows
	// (the row keeps its place and its age, so it stays visible).
	if row.Failed {
		row.Stage = "failed"
	}
	return row
}

// MergeQueued adds queued as extra rows of v's repository blocks (creating a
// block for a repository with no spend, agent or kill switch of its own
// yet), sorted in among the other runs by when each began. A run already
// shown live (its registry entry has appeared) is skipped, so a run that
// started since the queued snapshot was taken never duplicates. note, when
// not "", is a one-line reason the runs bucket could not be read; it is
// sanitised and kept on v either way.
func MergeQueued(v View, cfg Config, queued []QueuedRun, note string, now time.Time) View {
	v.QueuedNote = clean(note)
	if len(queued) == 0 {
		return v
	}
	index := map[string]int{}
	live := map[[2]string]bool{}
	for i, b := range v.Repos {
		index[b.Slug] = i
		for _, r := range b.Runs {
			live[[2]string{b.Slug, r.Run}] = true
		}
	}
	touched := map[string]bool{}
	for _, q := range queued {
		row := queuedRow(q, now)
		if live[[2]string{row.Slug, row.Run}] {
			continue // already shown as a live run: it has started since
		}
		i, ok := index[row.Slug]
		if !ok {
			v.Repos = append(v.Repos, RepoBlock{Slug: row.Slug, Name: repoDisplayName(row.Slug, cfg)})
			i = len(v.Repos) - 1
			index[row.Slug] = i
		}
		// The block's kill switch rides the row (D3704), as it does for a
		// registry row (Build): a queued run of a killed repository says
		// `killed` on its own row whether or not it has started.
		row.RepoKilled = v.Repos[i].Kill.On
		v.Repos[i].Runs = append(v.Repos[i].Runs, row)
		touched[row.Slug] = true
	}
	for slug := range touched {
		sortRuns(v.Repos[index[slug]].Runs)
	}
	sort.SliceStable(v.Repos, func(i, j int) bool { return lessRepoBlock(v.Repos[i], v.Repos[j]) })
	return v
}
