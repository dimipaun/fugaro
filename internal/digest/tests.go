package digest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testreg"
)

// testsReads is how many tests.json are read at once.
const testsReads = 16

// Tests is the report's test selection section. Only its counts are rendered:
// the names testreg.Report carries never reach a stored report (G1, D5017).
type Tests struct {
	testreg.Report
	// Unreadable counts the tests.json left out as corrupt or oversized.
	Unreadable int
}

// AddTests sets d.Tests. The section is optional, so a failed read leaves it
// out instead of failing the report: the returned line says why, "" when
// nothing was left out.
func (d *Digest) AddTests(ctx context.Context, b *blobx.Bucket, slug string, recs []runstore.Record, p Period) string {
	t, err := LoadTests(ctx, b, slug, recs, p)
	if err != nil {
		return "tests section left out: " + pluginwire.PrintableN(safetext.OneLine(err.Error()), 200)
	}
	d.Tests = t
	return ""
}

// LoadTests reads the tests.json of the period's runs from runs/<slug>/ alone
// (F20), and returns nil when none of them selected. recs are the records Build
// was handed.
func LoadTests(ctx context.Context, b *blobx.Bucket, slug string, recs []runstore.Record, p Period) (*Tests, error) {
	var ids []string
	for i := range recs {
		rec := &recs[i]
		if rec.FinishedAt != nil && p.Holds(*rec.FinishedAt) && task.ValidRunID(rec.RunID) && !challengerArm(rec) {
			ids = append(ids, rec.RunID)
		}
	}
	// Sorted, so the callers' record order cannot move a float sum (G3).
	slices.Sort(ids)
	ids = slices.Compact(ids)

	store := testreg.BucketStore{Bucket: b, Slug: slug}
	found := make([]*testreg.RunResult, len(ids))
	errs := make([]error, len(ids))
	sem := make(chan struct{}, testsReads)
	var wg sync.WaitGroup
	for i, id := range ids {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			found[i], errs[i] = store.ResultMax(ctx, id, runstore.MaxRecordBytes)
			if res := found[i]; res != nil {
				// Unused by the report, and the bulk of a record.
				res.Files, res.Changed = nil, nil
			}
		})
	}
	wg.Wait()

	var t Tests
	var results []testreg.RunResult
	var failed error
	for i, res := range found {
		switch {
		case errors.Is(errs[i], blobx.ErrForbidden):
			// The jobs' accounts cannot list, so GCS answers 403 for a run
			// that left no tests.json.
		case errors.Is(errs[i], runstore.ErrCorrupt), errors.Is(errs[i], blobx.ErrTooLarge):
			t.Unreadable++
		case errs[i] != nil:
			failed = cmp.Or(failed, errs[i])
		case res != nil:
			results = append(results, *res)
		}
	}
	if failed != nil {
		return nil, failed
	}
	t.Report = testreg.BuildReport(results, testreg.Registry{})
	if t.Selections == 0 {
		return nil, nil
	}
	return &t, nil
}

// testsMarkdown is the Tests section, "" for a period with no selections.
func testsMarkdown(t *Tests) string {
	if t == nil {
		return ""
	}
	var loop, end, total int
	for _, s := range t.Selected {
		loop, end, total = loop+s.Loop, end+s.End, total+min(s.Total, maxCount)
	}
	var b strings.Builder
	b.WriteString("## Tests\n\n")
	fmt.Fprintf(&b, "Test selection in the period's runs, counts only: `fugaro tests report` names files and missed tests.\n\n")
	fmt.Fprintf(&b, "Runs with a selection: %d of %d with a test record. Test files selected, summed over them: loop %d, end %d, of %d.\n\n",
		t.Selections, t.Runs, loop, end, total)
	b.WriteString("| verify | minutes | saved (estimate) | compile | caught |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, s := range []struct {
		name string
		testreg.ReportSplit
	}{{"loop", t.Loop}, {"end", t.End}} {
		fmt.Fprintf(&b, "| %s | %.1f | %.1f | %.1f | %d |\n",
			s.name, s.Seconds/60, s.SavedSeconds/60, s.CompileSeconds/60, s.Caught)
	}
	rate := "n/a"
	if t.CatchRate != nil {
		rate = fmt.Sprintf("%.0f%%", *t.CatchRate*100)
		if t.MissesCapped {
			rate = "at most " + rate
		}
	}
	fmt.Fprintf(&b, "\nCaught %d, missed %d (test files), catch rate %s. Selector cost %s.\n\n",
		t.Caught, t.Missed, rate, USD(usd(t.CostUSD)))
	if t.Unreadable > 0 {
		fmt.Fprintf(&b, "Unreadable test records left out: %d.\n\n", t.Unreadable)
	}
	return b.String()
}
