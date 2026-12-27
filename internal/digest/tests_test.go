package digest

//fugaro:labels runs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testreg"
)

// TestTestsSection: the section is counts only (G1, D5017), over the period's
// runs, and absent when none of them selected.
func TestTestsSection(t *testing.T) {
	const (
		sel     = "20261021-090000-aaaa"
		plain   = "20261021-100000-bbbb"
		corrupt = "20261021-110000-cccc"
		outside = "20261001-090000-dddd"
		planted = "person-1@example.invalid"
		shadow  = "20261021-120000-eeee"
	)
	ctx := context.Background()
	b := blobx.Wrap(memblob.OpenBucket(nil))
	put := func(id string, data []byte) {
		if err := b.WriteAll(ctx, "runs/app/"+id+"/tests.json", data, nil); err != nil {
			t.Fatal(err)
		}
	}
	result := func(id string, res testreg.RunResult) {
		data, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		put(id, data)
	}
	picks := []testreg.Pick{{Path: planted, Reason: planted}}
	full := testreg.RunResult{
		Run: planted, Changed: []string{planted},
		Files:       []testreg.FileResult{{Path: planted}},
		Selection:   &testreg.Selection{Loop: picks, End: append(picks, picks...), Total: 10},
		Loop:        testreg.Split{Seconds: 60, SavedSeconds: 600, CompileSeconds: 30, Caught: []string{planted}},
		CostUSD:     0.25,
		Misses:      []testreg.Miss{{Test: planted, File: planted, From: planted, To: planted}},
		FullCIError: planted,
	}
	result(sel, full)
	result(outside, full)
	result(shadow, full)
	result(plain, testreg.RunResult{})
	put(corrupt, []byte("{"))

	var recs []runstore.Record
	for _, id := range []string{sel, plain, corrupt, outside} {
		fin := time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC)
		if id == outside {
			fin = fin.AddDate(0, 0, -20)
		}
		recs = append(recs, runstore.Record{RunID: id, FinishedAt: &fin, Status: runstore.StatusSucceeded})
	}
	// A challenger arm is no run of the period (D568).
	fin := time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC)
	recs = append(recs, runstore.Record{RunID: shadow, FinishedAt: &fin, AB: &task.AB{Arm: task.ABArmChallenger}})
	p := week43(t)
	d := Build(recs, p)
	var err error
	if d.Tests, err = LoadTests(ctx, b, "app", recs, p); err != nil {
		t.Fatal(err)
	}
	out := string(Markdown(d))
	for _, want := range []string{
		"## Tests\n",
		"Runs with a selection: 1 of 2 with a test record. Test files selected, summed over them: loop 1, end 2, of 10.",
		"| loop | 1.0 | 10.0 | 0.5 | 1 |",
		"Caught 1, missed 1 (test files), catch rate 50%. Selector cost $0.25.",
		"Unreadable test records left out: 1.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, planted) {
		t.Errorf("the report prints a string of tests.json:\n%s", out)
	}
	if _, err := ReadSummary([]byte(out)); err != nil {
		t.Errorf("the section broke the summary block: %v", err)
	}

	got, err := LoadTests(ctx, b, "app", recs[1:2], p)
	if err != nil || got != nil {
		t.Errorf("a period with no selection: %+v, %v, want nil", got, err)
	}

	// A read that fails leaves the section out and says why.
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	d = Build(recs, p)
	left := d.AddTests(ctx, b, "app", recs, p)
	if !strings.HasPrefix(left, "tests section left out: reading runs/app/") || d.Tests != nil {
		t.Errorf("a failed read: line %q, tests %+v", left, d.Tests)
	}
	if out := string(Markdown(d)); strings.Contains(out, "## Tests") || !strings.Contains(out, "## Summary") {
		t.Errorf("a failed read changed more than the section:\n%s", out)
	}
}
