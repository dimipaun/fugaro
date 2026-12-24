package testreg

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestReportSeededMissLowersCatchRate(t *testing.T) {
	run := RunResult{
		Run: "r1", PR: 4, CostUSD: 0.5,
		Selection: &Selection{Loop: []Pick{{Path: "a_test.go"}}, End: []Pick{{Path: "a_test.go"}, {Path: "b_test.go"}}, Total: 9},
		Loop:      Split{Seconds: 2, SavedSeconds: 8, Caught: []string{"a_test.go"}},
		End:       Split{Seconds: 3, CompileSeconds: 1, Caught: []string{"a_test.go", "b_test.go"}},
	}
	reg := Registry{Files: map[string]Entry{
		"a_test.go":       {Durations: []float64{1}},
		"slow_test.go":    {Durations: []float64{40}},
		"b\x1b\u202e.go":  {Durations: []float64{90}, Flaky: 2, Runs: 5},
		"c_test.go":       {Flaky: 1, Runs: 5},
		"no_data_test.go": {},
	}}
	before := BuildReport([]RunResult{run}, reg)
	if before.Caught != 2 || before.Loop.Caught != 1 || before.End.Caught != 2 || *before.CatchRate != 1 {
		t.Fatalf("before: %+v", before)
	}

	// Two tests of one file are one missed file, and a repeated record counts once.
	miss := []Miss{
		{Test: "p.TestOne", File: "m_test.go", From: "a", To: "b"},
		{Test: "p.TestTwo\x1b[31m", File: "m_test.go", From: "a", To: "b"},
	}
	got := BuildReport([]RunResult{run, {Run: "r2", Misses: miss}, {Run: "r3", Misses: miss}}, reg)
	if got.Missed != 1 || len(got.Misses) != 2 || got.Misses[0].Test != "p.TestOne" || *got.CatchRate >= *before.CatchRate || got.MissesCapped {
		t.Fatalf("after: %+v", got)
	}
	if got.Runs != 3 || got.Selections != 1 || got.Selected[0] != (RunSelect{Run: "r1", PR: 4, Loop: 1, End: 2, Total: 9}) {
		t.Errorf("selections: %+v", got.Selected)
	}
	if got.Loop.SavedSeconds != 8 || got.End.CompileSeconds != 1 || got.CostUSD != 0.5 {
		t.Errorf("sums: %+v %+v %v", got.Loop, got.End, got.CostUSD)
	}
	if got.Slowest[1].Path != "slow_test.go" || len(got.Slowest) != 3 || got.Flakiest[0].Flaky != 2 || len(got.Flakiest) != 2 {
		t.Errorf("registry: %+v %+v", got.Slowest, got.Flakiest)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{got.Flakiest[0].Path, got.Slowest[0].Path, got.Misses[1].Test} {
		if strings.ContainsAny(s, "\x1b\u202e") {
			t.Errorf("unprintable text kept: %q in %s", s, data)
		}
	}
}

func TestReportBoundsSumsAndNamesTheMissCap(t *testing.T) {
	var misses []Miss
	for i := range maxMisses {
		misses = append(misses, Miss{Test: fmt.Sprintf("p.Test%d", i), From: "a", To: "b"})
	}
	huge := RunResult{CostUSD: 1e308, Loop: Split{Seconds: 1e308}, End: Split{SavedSeconds: -5}, Misses: misses}
	got := BuildReport([]RunResult{huge, huge}, Registry{})
	if _, err := json.Marshal(got); err != nil {
		t.Fatal(err)
	}
	if !got.MissesCapped || got.Missed != maxMisses || got.End.SavedSeconds != 0 {
		t.Errorf("capped %v, missed %d, saved %v", got.MissesCapped, got.Missed, got.End.SavedSeconds)
	}
	if empty := BuildReport(nil, Registry{}); empty.CatchRate != nil {
		t.Errorf("a rate from nothing: %v", *empty.CatchRate)
	}
}
