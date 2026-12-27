package testreg

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// ReportVersion is the schema of Report.
const ReportVersion = 1

// reportTop is how many of the slowest and of the flakiest files are listed.
const reportTop = 20

// Result returns a run's tests.json, or nil when the run left none.
func (s BucketStore) Result(ctx context.Context, run string) (*RunResult, error) {
	return s.ResultMax(ctx, run, maxPendingBytes)
}

// ResultMax is Result with the reader's own size cap.
func (s BucketStore) ResultMax(ctx context.Context, run string, limit int) (*RunResult, error) {
	key := "runs/" + s.Slug + "/" + run + "/tests.json"
	data, _, err := s.read(ctx, key, limit)
	if errors.Is(err, blobx.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", key, err)
	}
	var res RunResult
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, fmt.Errorf("reading %s: %w: %w", key, runstore.ErrCorrupt, err)
	}
	res.Run = run
	return &res, nil
}

// Report is the figures of one period (spec section 3). Every string in it is
// safe to print.
type Report struct {
	// Runs is the runs that left a record; Selections those that selected.
	Runs       int         `json:"runs"`
	Selections int         `json:"selections"`
	Selected   []RunSelect `json:"selected"`
	Loop       ReportSplit `json:"loop"`
	End        ReportSplit `json:"end"`
	// Caught, Missed and CatchRate count test files, not tests: a run's caught
	// files are counted once across loop and end, and a range's missed tests
	// once per file (a test with no file counts alone).
	Caught int `json:"caught"`
	Missed int `json:"missed"`
	// CatchRate is absent when nothing was caught or missed.
	CatchRate *float64 `json:"catch_rate,omitempty"`
	// MissesCapped means a CI range reached the cap on recorded misses, so
	// Missed is a floor and CatchRate a ceiling.
	MissesCapped bool    `json:"misses_capped"`
	Misses       []Miss  `json:"misses"`
	CostUSD      float64 `json:"selector_cost_usd"`
	// FullCIUnread counts the runs that did not fully read full CI, and
	// FullCIError is the newest one's reason.
	FullCIUnread int           `json:"full_ci_unread"`
	FullCIError  string        `json:"full_ci_error,omitempty"`
	Slowest      []SlowFile    `json:"slowest"`
	Flakiest     []FlakyRecord `json:"flakiest"`
}

// RunSelect is one run's selection against the whole suite, in test files.
type RunSelect struct {
	Run   string `json:"run"`
	PR    int    `json:"pr,omitempty"`
	Loop  int    `json:"loop"`
	End   int    `json:"end"`
	Total int    `json:"total"`
}

// ReportSplit is the period's sum of one Split.
type ReportSplit struct {
	Seconds        float64 `json:"seconds"`
	CompileSeconds float64 `json:"compile_seconds"`
	SavedSeconds   float64 `json:"saved_seconds"`
	// Caught counts test files, per run.
	Caught int `json:"caught"`
}

// SlowFile is a test file and its median duration.
type SlowFile struct {
	Path    string  `json:"path"`
	Seconds float64 `json:"seconds"`
}

// FlakyRecord is a test file's flaky results out of its runs.
type FlakyRecord struct {
	Path  string `json:"path"`
	Flaky int    `json:"flaky"`
	Runs  int    `json:"runs"`
}

// BuildReport computes a period's report. The figures come from the period's
// results alone; the slowest and flakiest files are the registry's.
func BuildReport(results []RunResult, reg Registry) Report {
	r := Report{Selected: []RunSelect{}, Misses: []Miss{}, Slowest: []SlowFile{}, Flakiest: []FlakyRecord{}}
	missed := map[Miss]bool{}
	var unreadAt time.Time
	for _, res := range results {
		r.Runs++
		if s := res.Selection; s != nil {
			r.Selections++
			r.Selected = append(r.Selected, RunSelect{
				Run: printable(res.Run), PR: res.PR,
				Loop: len(s.Loop), End: len(s.End), Total: max(0, s.Total),
			})
		}
		both := map[string]bool{}
		addSplit(&r.Loop, res.Loop, both)
		addSplit(&r.End, res.End, both)
		r.Caught += len(both)
		r.CostUSD += bounded(res.CostUSD)
		if res.FullCIError != "" {
			r.FullCIUnread++
			if !res.At.Before(unreadAt) {
				unreadAt, r.FullCIError = res.At, printable(res.FullCIError)
			}
		}
		for _, m := range res.Misses {
			m = Miss{Test: printable(m.Test), File: printable(m.File), From: printable(m.From), To: printable(m.To)}
			// Two records of one miss are one miss, whatever file each names.
			key := Miss{Test: m.Test, From: m.From, To: m.To}
			if !missed[key] {
				missed[key] = true
				r.Misses = append(r.Misses, m)
			}
		}
	}

	perRange := map[[2]string]int{}
	files := map[Miss]bool{}
	for _, m := range r.Misses {
		rng := [2]string{m.From, m.To}
		perRange[rng]++
		r.MissesCapped = r.MissesCapped || perRange[rng] >= maxMisses
		unit := Miss{File: m.File, From: m.From, To: m.To}
		if m.File == "" {
			unit.Test = m.Test
		}
		files[unit] = true
	}
	r.Missed = len(files)
	if n := r.Caught + r.Missed; n > 0 {
		rate := float64(r.Caught) / float64(n)
		r.CatchRate = &rate
	}

	cost := costs(reg)
	paths := slices.Sorted(maps.Keys(reg.Files))
	for _, path := range paths {
		e := reg.Files[path]
		if slices.ContainsFunc(e.Durations, func(s float64) bool { return s > 0 }) {
			r.Slowest = append(r.Slowest, SlowFile{Path: path, Seconds: cost(path)})
		}
		if e.Flaky > 0 {
			r.Flakiest = append(r.Flakiest, FlakyRecord{Path: path, Flaky: e.Flaky, Runs: max(e.Runs, e.Flaky)})
		}
	}
	slices.SortStableFunc(r.Slowest, func(a, b SlowFile) int { return cmp.Compare(b.Seconds, a.Seconds) })
	// Most flaky results first; of equals, the one flaky in fewer runs.
	slices.SortStableFunc(r.Flakiest, func(a, b FlakyRecord) int {
		return cmp.Or(cmp.Compare(b.Flaky, a.Flaky), cmp.Compare(a.Runs, b.Runs))
	})
	r.Slowest = r.Slowest[:min(len(r.Slowest), reportTop)]
	r.Flakiest = r.Flakiest[:min(len(r.Flakiest), reportTop)]
	for i := range r.Slowest {
		r.Slowest[i].Path = printable(r.Slowest[i].Path)
	}
	for i := range r.Flakiest {
		r.Flakiest[i].Path = printable(r.Flakiest[i].Path)
	}
	return r
}

// addSplit adds one run's split to sum, and its caught files to the run's set.
func addSplit(sum *ReportSplit, s Split, run map[string]bool) {
	sum.Seconds += bounded(s.Seconds)
	sum.CompileSeconds += bounded(s.CompileSeconds)
	sum.SavedSeconds += bounded(s.SavedSeconds)
	mine := map[string]bool{}
	for _, f := range s.Caught {
		mine[f], run[f] = true, true
	}
	sum.Caught += len(mine)
}

// bounded clamps a figure read from a run record, which the agent can write: a
// sum of huge ones is +Inf, which JSON cannot carry.
func bounded(v float64) float64 { return min(max(v, 0), maxSeconds) }

func printable(s string) string { return pluginwire.PrintableN(s, maxCaseID) }
