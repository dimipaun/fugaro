package runner

import (
	"context"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/testreg"
	"github.com/dimipaun/fugaro/internal/verify"
)

// recordTestHistory writes what this run's verifies, the agent's included, saw
// of each test file (D5008). It only reports: the agent can write every input,
// and nothing here is trusted by this run. A failure warns and no more.
func (r *run) recordTestHistory(ctx context.Context) {
	// A challenger arm repeats its pair's run; counting it would count twice.
	if r.shadow || r.d.Bucket == nil || r.verifySettings == nil || !r.verifySettings.TestHistory {
		return
	}
	records, err := r.verifyRecords()
	if err != nil {
		r.warnTestHistory(err)
		return
	}
	var runs []verifyCases
	for _, rec := range records {
		if rec.Kind != verify.KindTest {
			continue
		}
		cases, err := verify.Cases(r.d.StateDir, rec.N)
		if err != nil {
			r.warnTestHistory(err)
			continue
		}
		if len(cases) > 0 {
			runs = append(runs, verifyCases{rec: rec, cases: cases})
		}
	}
	if len(runs) == 0 {
		return
	}
	files, unmapped := fileResults(r.d.WorkDir, runs)
	for i := range files {
		files[i].Path = r.redact(files[i].Path)
	}
	if unmapped > 0 {
		r.d.Log.Info("test cases that map to no test file are not in the history", "count", unmapped)
	}
	res := testreg.RunResult{Run: r.rec.RunID, At: r.d.Now().UTC(), Files: files}
	if r.rec.PR != nil {
		res.PR = r.rec.PR.Number
	}
	if r.rec.ChangedFiles != nil {
		res.Changed = r.redactAll(r.rec.ChangedFiles.Paths)
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordWriteTimeout)
	defer cancel()
	if err := (testreg.BucketStore{Bucket: r.d.Bucket, Slug: r.d.Store.Slug()}).Record(wctx, res); err != nil {
		r.warnTestHistory(err)
	}
}

func (r *run) warnTestHistory(err error) {
	r.d.Log.Warn("test history not saved", "err", safetext.OneLine(r.redact(err.Error())))
}

// verifyCases is one test verify and the cases its reports held.
type verifyCases struct {
	rec   verify.Record
	cases []verify.TestCase
}

// fileResults folds every verify's cases into one row per test file. A case
// that both failed and passed on one commit with a clean tree is flaky; any
// other failure is real, one a later commit fixed included.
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
			case v.rec.CleanTree && failed[k] && passed[k]:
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
