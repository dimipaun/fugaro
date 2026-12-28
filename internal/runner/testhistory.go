package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/testreg"
	"github.com/dimipaun/fugaro/internal/verify"
)

// maxHistoryCaseBytes caps the cases files one run's history reads: the agent
// can write them, and any number of records.
const maxHistoryCaseBytes = 64 << 20

// recordTestHistory writes what this run's verifies, the agent's included, saw
// of each test file (D5008). It only reports: the agent can write every input,
// and nothing here is trusted by this run. It waits at most recordWriteTimeout,
// and a failure warns and no more.
func (r *run) recordTestHistory(ctx context.Context) {
	if !r.keepsTestHistory() {
		return
	}
	// Everything the goroutine needs is copied here: it may outlive this call.
	secrets := slices.Clone(r.secretList())
	h := testHistory{
		// Reads only the state directory and the mutex-held records.
		records:  r.verifyRecords,
		stateDir: r.d.StateDir,
		root:     r.d.WorkDir,
		redact:   func(s string) string { return agent.Redact(s, secrets) },
		log:      r.d.Log,
		store:    r.testStore(),
		res:      testreg.RunResult{Run: r.rec.RunID, At: r.d.Now().UTC()},
	}
	if r.rec.PR != nil {
		h.res.PR = r.rec.PR.Number
	}
	if r.rec.ChangedFiles != nil {
		for _, p := range r.rec.ChangedFiles.Paths {
			h.res.Changed = append(h.res.Changed, h.redact(p))
		}
	}
	h.res.Selection, h.res.CostUSD, h.registry = r.testSelectionResult()
	failing, unplaced := r.lastFailures()
	for _, f := range failing {
		h.res.Failing = append(h.res.Failing, h.redact(f))
	}
	h.res.Unplaced = unplaced
	h.res.FullCIError = h.redact(r.tests.fullCIErr)
	for _, m := range r.tests.misses {
		h.res.Misses = append(h.res.Misses, testreg.Miss{Test: h.redact(m.Test), File: h.redact(m.File), From: m.From, To: m.To})
	}
	if h.res.Selection != nil {
		for _, picks := range [][]testreg.Pick{h.res.Selection.Loop, h.res.Selection.End} {
			for i := range picks {
				p := picks[i]
				picks[i] = testreg.Pick{Path: h.redact(p.Path), Rule: p.Rule, Reason: h.redact(p.Reason), Seconds: p.Seconds}
			}
		}
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordWriteTimeout)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- fmt.Errorf("panic: %v", p)
			}
		}()
		done <- h.save(wctx)
	}()
	var err error
	select {
	case err = <-done:
	case <-wctx.Done():
		err = wctx.Err()
	}
	if err != nil {
		h.warn(err)
	}
}

// testHistory is what saving a run's history reads, none of it the run itself.
type testHistory struct {
	records        func() ([]verify.Record, error)
	stateDir, root string
	redact         func(string) string
	log            *slog.Logger
	store          testreg.BucketStore
	res            testreg.RunResult
	// registry is what the selection was made from, for the time it saved.
	registry testreg.Registry
}

func (h testHistory) warn(err error) {
	h.log.Warn("test history not saved", "err", safetext.OneLine(h.redact(err.Error())))
}

func (h *testHistory) save(ctx context.Context) error {
	records, err := h.records()
	if err != nil {
		return err
	}
	var runs []verifyCases
	left := int64(maxHistoryCaseBytes)
	seen := map[int]bool{}
	for _, rec := range records {
		// A record's number is what its file says, so one may repeat.
		if rec.Kind != verify.KindTest || seen[rec.N] {
			continue
		}
		seen[rec.N] = true
		cases, n, err := verify.Cases(h.stateDir, rec.N, left)
		left -= n
		if err != nil {
			h.warn(err)
			if errors.Is(err, verify.ErrCasesTooBig) {
				break
			}
			continue
		}
		if len(cases) > 0 {
			runs = append(runs, verifyCases{rec: rec, cases: cases})
			h.split(rec, cases)
		}
	}
	if len(runs) == 0 && h.res.Selection == nil && len(h.res.Misses) == 0 && len(h.res.Failing) == 0 && !h.res.Unplaced && h.res.FullCIError == "" {
		return nil
	}
	files, unmapped := fileResults(h.root, runs)
	for i := range files {
		files[i].Path = h.redact(files[i].Path)
	}
	if unmapped > 0 {
		h.log.Info("test cases that map to no test file are not in the history", "count", unmapped)
	}
	h.res.Files = files
	return h.store.Record(ctx, h.res)
}

// split adds a selected verify's time to the loop's or the end's share. What
// its cases do not account for is compile time.
func (h *testHistory) split(rec verify.Record, cases []verify.TestCase) {
	sel := rec.TestSelection
	if sel == nil || !rec.Runner {
		return
	}
	into := &h.res.Loop
	if sel.End {
		into = &h.res.End
	}
	files, _ := fileResults(h.root, []verifyCases{{rec: rec, cases: cases}})
	seconds := 0.0
	for _, f := range files {
		seconds += f.Seconds
		if path := h.redact(f.Path); f.Failed && !slices.Contains(into.Caught, path) {
			into.Caught = append(into.Caught, path)
		}
	}
	into.Seconds += seconds
	into.CompileSeconds += max(0, rec.DurationS-seconds)
	// A rerun is handed no list to measure the saving against, and a list that
	// was shortened or not stored whole would count files that ran as saved.
	if !rec.Rerun && sel.PassedBefore == 0 && len(sel.Files) >= sel.Selected {
		into.SavedSeconds += testreg.Saved(h.registry, sel.Files)
	}
}

// verifyCases is one test verify and the cases its reports held.
type verifyCases struct {
	rec   verify.Record
	cases []verify.TestCase
}

// fileResults folds every verify's cases into one row per test file. A case
// is flaky if it failed and then passed within one report, or both failed and
// passed on one commit with a clean tree; any other failure is real, one a
// later commit fixed included.
func fileResults(root string, runs []verifyCases) (out []testreg.FileResult, unmapped int) {
	type at struct{ sha, id string }
	passed, failed := map[at]bool{}, map[at]bool{}
	byID := map[string]verify.TestCase{}
	for _, v := range runs {
		for _, c := range v.cases {
			if c.Skipped {
				continue
			}
			if byID[c.ID].File == "" {
				byID[c.ID] = c
			}
			if v.rec.CleanTree {
				if k := (at{v.rec.HeadSHA, c.ID}); c.Failed {
					failed[k] = true
				} else {
					passed[k] = true
				}
			}
		}
	}
	mapped, unmapped := testreg.MapCases(root, slices.Collect(maps.Values(byID)))
	fileOf := map[string]string{}
	for file, cases := range mapped {
		// A report's `file` may name the source under test, which the selector
		// would then take for a test file.
		if strings.HasSuffix(file, ".go") && !strings.HasSuffix(file, "_test.go") {
			unmapped += len(cases)
			continue
		}
		for _, c := range cases {
			fileOf[c.ID] = file
		}
	}
	rows := map[string]*testreg.FileResult{}
	longest := map[string]time.Duration{}
	for _, v := range runs {
		// One execution of each case: a report may list a case twice.
		took := map[string]time.Duration{}
		bad, rerun := map[string]bool{}, map[string]bool{}
		for _, c := range v.cases {
			switch {
			case c.Skipped:
			case c.Failed:
				bad[c.ID] = true
			case bad[c.ID]:
				rerun[c.ID] = true
			}
		}
		for _, c := range v.cases {
			file := fileOf[c.ID]
			if file == "" || c.Skipped {
				continue
			}
			row := rows[file]
			if row == nil {
				row = &testreg.FileResult{Path: file}
				rows[file] = row
			}
			took[c.ID] = max(took[c.ID], c.Duration)
			k := at{v.rec.HeadSHA, c.ID}
			switch {
			case rerun[c.ID] || v.rec.CleanTree && failed[k] && passed[k]:
				row.Flaky = true
			case c.Failed:
				row.Failed = true
			}
		}
		sums := map[string]time.Duration{}
		for id, d := range took {
			if hasParent(id, took) {
				continue
			}
			file := fileOf[id]
			sums[file] += min(d, math.MaxInt64-sums[file])
		}
		// The longest verify of a file is its whole run; a rerun times a part.
		for file, d := range sums {
			longest[file] = max(longest[file], d)
		}
	}
	for _, file := range slices.Sorted(maps.Keys(rows)) {
		row := rows[file]
		row.Seconds = longest[file].Seconds()
		out = append(out, *row)
	}
	return out, unmapped
}

// hasParent is whether id is a subtest of a case in ids, whose time already
// holds its own.
func hasParent(id string, ids map[string]time.Duration) bool {
	// shortcut: the first few slashes past an import path; an ID is untrusted
	// and of any length.
	for i, seen := 0, 0; i < len(id) && seen < 32; i++ {
		if id[i] != '/' {
			continue
		}
		seen++
		if _, ok := ids[id[:i]]; ok {
			return true
		}
	}
	return false
}
