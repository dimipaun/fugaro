package watch

import (
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// FinishedRunsEqual reports whether two scans are the same finished rows.
// FinishedRun carries the run's context repositories (FL3b), a slice, so the
// struct is no longer comparable and the watch loop's slices.Equal cannot
// compare two scans; it asks this instead. The whole value is compared,
// context repositories included: a scan that learns them is a frame worth
// repainting.
func FinishedRunsEqual(a, b []FinishedRun) bool {
	return reflect.DeepEqual(a, b)
}

// FinishedRun is a run whose result.json exists, read from the runs bucket
// by the same scanner as queued runs (design generic-tool §10.1).
type FinishedRun struct {
	Run, Slug, Title, Workflow string
	Status                     string // runstore status: succeeded, failed, unreviewed, halted, cancelled, infra_error, paused
	Outcome                    string // ready, draft, none, reviewed, artifacts
	// Recipe is the recipe the run launched under, as runview.Row.Recipe reads
	// it (the record's, else the task's); "" when neither names one. It is
	// carried so a finished row can say it too (F14): the recipe filter covers
	// finished rows, and `watch --json` writes it as `recipe`.
	Recipe string
	// ContextRepos are the repositories the run read and never wrote, from the
	// stored task; a finished row is a run's row and names them too (D3705).
	// MergeFinished joins them to the block's name as the row's AllRepos.
	ContextRepos []string
	PRNumber     int
	PRURL        string
	// LaunchedBy is who started the run, as its launch.json recorded it (""
	// when there is no launch.json, or the one there recorded no launcher).
	LaunchedBy string
	// RequestedBy is who asked for the run, as its task.json says.
	RequestedBy string
	FinishedAt  time.Time
}

// cleanURL is url made safe to show: only an https:// URL of at most 200
// bytes, after clean; anything else (a scheme watch should never link to,
// or bucket text past the length a real URL needs) becomes "", since a PR
// URL is bucket text and so untrusted.
func cleanURL(url string) string {
	s := clean(url)
	if !strings.HasPrefix(s, "https://") || len(s) > 200 {
		return ""
	}
	return s
}

// isFailure reports whether status, a FinishedRun's runstore status, is one
// of the design's failure statuses (generic-tool §10.3, the retention rule
// a later task uses): failed, halted or infra_error. succeeded, cancelled and
// unreviewed are not failures: a cancelled run was withdrawn, not botched,
// and an unreviewed run finished its loop and pushed what nobody read, so its
// draft is a thing to look at rather than an outage (spec §8.4, D996).
//
// A paused run is not one either (contract-pause, R15): it stopped its own
// execution to be resumed by its chain, so it is listed — the row's own word
// for it is PAUSED, which is neither a failure nor a success — and it is named
// here rather than left to the return below so the word is answered rather
// than assumed.
func isFailure(status string) bool {
	switch status {
	case string(runstore.StatusFailed), string(runstore.StatusHalted), string(runstore.StatusInfraError):
		return true
	case string(runstore.StatusPaused):
		return false
	}
	return false
}

// finishedRow is f as a RunRow, aged as of now.
func finishedRow(f FinishedRun, now time.Time) RunRow {
	return RunRow{
		Run: clean(f.Run), Slug: budget.Key(f.Slug), Title: dash(clean(f.Title)), Stage: clean(f.Status),
		Round: "-", Verify: "-", Models: "-", Source: "-", Workflow: clean(f.Workflow),
		Recipe:     clean(f.Recipe),
		LaunchedBy: safetext.Field(f.LaunchedBy), Requester: clean(f.RequestedBy),
		Age: max(now.Sub(f.FinishedAt), 0), HasAge: true,
		Finished: true, Failed: isFailure(f.Status), Outcome: clean(f.Outcome),
		PRURL: cleanURL(f.PRURL), PRNumber: f.PRNumber, StartedAt: f.FinishedAt.UnixMilli(),
		Paused: f.Status == string(runstore.StatusPaused),
	}
}

// MergeFinished adds fin as extra, finished rows of v's repository blocks
// (creating a block for a repository with no spend, agent or kill switch of
// its own yet, named and ordered the same way MergeQueued would), newest
// first. A run already shown live (its registry entry has not yet been
// deleted) is skipped.
func MergeFinished(v View, cfg Config, fin []FinishedRun, now time.Time) View {
	live := map[string]bool{}
	for _, b := range v.Repos {
		for _, r := range b.Runs {
			live[b.Slug+"/"+r.Run] = true
		}
	}
	idx := map[string]int{}
	for i, b := range v.Repos {
		idx[b.Slug] = i
	}
	touched := map[string]bool{}
	for _, f := range fin {
		slug := budget.Key(f.Slug)
		if live[slug+"/"+clean(f.Run)] {
			continue
		}
		i, ok := idx[slug]
		if !ok {
			v.Repos = append(v.Repos, RepoBlock{Slug: slug, Name: repoDisplayName(slug, cfg)})
			i = len(v.Repos) - 1
			idx[slug] = i
		}
		row := finishedRow(f, now)
		// The block's name is the run's written repository as every view spells
		// it, so the row's AllRepos starts there and then names what it reads
		// (D3705), exactly as a live row's does.
		row.AllRepos = allRepos(v.Repos[i].Name, f.ContextRepos)
		v.Repos[i].Finished = append(v.Repos[i].Finished, row)
		touched[slug] = true
	}
	for slug := range touched {
		i := idx[slug]
		sort.SliceStable(v.Repos[i].Finished, func(a, b int) bool {
			return v.Repos[i].Finished[a].StartedAt > v.Repos[i].Finished[b].StartedAt // newest first
		})
	}
	sort.SliceStable(v.Repos, func(i, j int) bool { return lessRepoBlock(v.Repos[i], v.Repos[j]) })
	return v
}
