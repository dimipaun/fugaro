package testreg

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestRunResultIgnoresUnknownFields(t *testing.T) {
	const doc = `{"run":"r1","pr":7,"later":1,"loop":{"seconds":2,"later":true},
		"selection":{"total":3,"loop":[{"path":"a_test.go","later":"x"}]}}`
	var got RunResult
	if err := json.Unmarshal([]byte(doc), &got); err != nil {
		t.Fatal(err)
	}
	want := RunResult{Run: "r1", PR: 7, Loop: Split{Seconds: 2},
		Selection: &Selection{Total: 3, Loop: []Pick{{Path: "a_test.go"}}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// The golden files pin the stored names: a renamed field would silently lose
// what another release wrote.
func TestStoredJSONNames(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	pick := Pick{Path: "a_test.go", Rule: 1, Reason: "edited", Seconds: 1.5}
	split := Split{Seconds: 2, CompileSeconds: 3, SavedSeconds: 4, Caught: []string{"a_test.go"}}
	for name, doc := range map[string]any{
		"run_result.json": RunResult{
			Run: "r1", At: at, PR: 7, Changed: []string{"a.go"},
			Files:     []FileResult{{Path: "a_test.go", Seconds: 1.5, Failed: true, Flaky: true}},
			Selection: &Selection{Loop: []Pick{pick}, End: []Pick{pick}, Total: 3, CostUSD: 0.5},
			Loop:      split, End: split, CostUSD: 1,
			Misses: []Miss{{Test: "p.TestA", File: "a_test.go", From: "s1", To: "s2"}},
		},
		"registry.json": Registry{
			Files: map[string]Entry{"a_test.go": {
				Hash: "h", Names: []string{"TestA"}, Summary: &Summary{Hash: "h", Text: "tests a"},
				Durations: []float64{1.5}, Runs: 3, Failures: 2, Flaky: 1, FlakyMarks: []bool{true},
				LastFailure: &Failure{At: at, Changed: []string{"a.go"}},
			}},
			Dirs:     map[string]Summary{"internal": {Hash: "h", Text: "code"}},
			Selected: map[int][]string{7: {"a_test.go"}},
			LastFull: &FullRun{ID: 9, SHA: "s1", Passed: map[string]bool{"p.TestA": true}},
			Ingested: []int64{9},
			Folded:   []string{"r1"},
		},
	} {
		got, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil || string(want) != string(got)+"\n" {
			t.Errorf("%s differs (%v); got:\n%s", name, err, got)
		}
	}
}

func TestStubsReturnEmpty(t *testing.T) {
	ctx := context.Background()
	var store Store = StubStore{}
	var selector Selector = StubSelector{}
	called := false
	reg, err := store.Fold(ctx, func(*Registry) { called = true })
	if err != nil || called || !reflect.DeepEqual(reg, Registry{}) {
		t.Errorf("Fold = %+v, %v, edit called %v", reg, err, called)
	}
	if reg, err := store.Load(ctx); err != nil || !reflect.DeepEqual(reg, Registry{}) {
		t.Errorf("Load = %+v, %v", reg, err)
	}
	if err := store.Record(ctx, RunResult{}); err != nil {
		t.Error(err)
	}
	if sel, err := selector.Select(ctx, Request{}); err != nil || !reflect.DeepEqual(sel, Selection{}) {
		t.Errorf("Select = %+v, %v", sel, err)
	}
}
