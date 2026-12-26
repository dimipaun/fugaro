package testreg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func checkout(t *testing.T, files ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("package p\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func paths(picks []Pick) []string {
	var out []string
	for _, p := range picks {
		out = append(out, p.Path)
	}
	return out
}

func took(seconds ...float64) Entry { return Entry{Durations: seconds} }

// answering is a model that gives each listed path its likelihood.
func answering(likelihood map[string]float64) Model {
	return func(context.Context, string, string) (Answer, error) {
		var ans struct {
			Picks []modelPick `json:"picks"`
		}
		for p, l := range likelihood {
			ans.Picks = append(ans.Picks, modelPick{Path: p, Likelihood: l, Reason: "why\n" + p})
		}
		data, err := json.Marshal(ans)
		return Answer{Text: "```json\n" + string(data) + "\n```", CostUSD: 0.25}, err
	}
}

func run(t *testing.T, m Model, req Request) Selection {
	t.Helper()
	sel, err := Budgeted{Model: m}.Select(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return sel
}

func TestSelectOrder(t *testing.T) {
	root := checkout(t, "a/x.go", "a/x_test.go", "a/edited_test.go", "b/past_test.go",
		"c/slow_test.go", "c/fast_test.go", "c/flaky_test.go", "web/y.ts", "web/__tests__/y.test.tsx",
		"node_modules/n.test.js", "a/testdata/d_test.go")
	flaky := Entry{FlakyMarks: []bool{true, false}}
	sel := run(t, answering(map[string]float64{
		"c/slow_test.go": 0.9, "c/fast_test.go": 0.5, "c/flaky_test.go": 1,
		"node_modules/n.test.js": 1, "../etc/passwd": 1, "a/x.go": 1,
	}), Request{
		Dir: root, Changed: []string{"a/x.go", "a/edited_test.go", "a/gone_test.go", "web/y.ts"},
		LoopBudget: time.Hour, FinalBudget: time.Hour,
		Registry: Registry{Files: map[string]Entry{
			"b/past_test.go":  {LastFailure: &Failure{Changed: []string{"a/x.go"}}},
			"c/slow_test.go":  took(10),
			"c/fast_test.go":  took(1),
			"c/flaky_test.go": flaky,
			"gone_test.go":    took(1),
		}},
	})
	want := []string{"a/edited_test.go", "a/x_test.go", "web/__tests__/y.test.tsx", "b/past_test.go", "c/fast_test.go", "c/slow_test.go"}
	if got := paths(sel.Loop); !slices.Equal(got, want) {
		t.Errorf("loop = %v, want %v", got, want)
	}
	var rules []int
	for _, p := range sel.Loop {
		rules = append(rules, p.Rule)
	}
	if !slices.Equal(rules, []int{1, 2, 2, 3, 4, 4}) {
		t.Errorf("rules = %v", rules)
	}
	if sel.Total != 7 || sel.CostUSD != 0.25 || sel.Loop[4].Reason != "why c/fast_test.go" {
		t.Errorf("total %d, cost %v, reason %q", sel.Total, sel.CostUSD, sel.Loop[4].Reason)
	}
}

func TestSelectBudget(t *testing.T) {
	root := checkout(t, "e_test.go", "a_test.go", "b_test.go", "c_test.go", "forged_test.go", "free_test.go", "new_test.go")
	sel := run(t, answering(map[string]float64{
		"a_test.go": 0.9, "b_test.go": 0.8, "c_test.go": 0.01, "forged_test.go": 1, "free_test.go": 0.2, "new_test.go": 0.05,
	}), Request{
		Dir: root, Changed: []string{"e_test.go"},
		LoopBudget: 100 * time.Second, FinalBudget: 250 * time.Second,
		Registry: Registry{Files: map[string]Entry{
			// Flaky: rule 1 takes it anyway.
			"e_test.go":      {Durations: []float64{90}, FlakyMarks: []bool{true}},
			"a_test.go":      took(5),
			"b_test.go":      took(50),
			"c_test.go":      took(4),
			"forged_test.go": took(math.MaxFloat64, math.MaxFloat64),
			"free_test.go":   took(1e-12),
		}},
	})
	// b ranks above c and does not fit: it is skipped, and c is still taken.
	if got, want := paths(sel.Loop), []string{"e_test.go", "free_test.go", "a_test.go", "c_test.go"}; !slices.Equal(got, want) {
		t.Errorf("loop = %v, want %v", got, want)
	}
	// The end is the loop plus further fill: new costs the median.
	if got, want := paths(sel.End), append(paths(sel.Loop), "b_test.go", "new_test.go"); !slices.Equal(got, want) {
		t.Errorf("end = %v, want %v", got, want)
	}
	if s := sel.End[1].Seconds; s != minSeconds {
		t.Errorf("free costs %v", s)
	}
}

func TestSelectSlowFiles(t *testing.T) {
	files := []string{"e_test.go", "x.go"}
	reg := Registry{Files: map[string]Entry{"e_test.go": took(1000), "s_test.go": took(100)}}
	likely := map[string]float64{"s_test.go": 1}
	for i := range 20 {
		f := "f" + strconv.Itoa(i) + "_test.go"
		files = append(files, f)
		reg.Files[f], likely[f] = took(1200), 1
	}
	sel := run(t, answering(likely), Request{
		Dir: checkout(t, append(files, "s_test.go")...), Changed: []string{"e_test.go"}, Registry: reg,
		LoopBudget: 100 * time.Second, FinalBudget: 250 * time.Second,
	})
	// The changed file is charged a loop budget, leaving the end room for s;
	// none of the 1200s files fits.
	if got := paths(sel.End); !slices.Equal(got, []string{"e_test.go", "s_test.go"}) || sel.End[0].Seconds != 1000 {
		t.Errorf("end = %v", sel.End)
	}
}

func TestSelectNamedSource(t *testing.T) {
	root := checkout(t, "a/x.py", "a/test_x.py", "b/test_past.py")
	sel := run(t, nil, Request{
		Dir: root, Changed: []string{"a/x.py"}, LoopBudget: time.Hour, FinalBudget: time.Hour,
		// A report's file= put the source itself in the registry.
		Registry: Registry{Files: map[string]Entry{
			"a/x.py":         took(1),
			"b/test_past.py": {LastFailure: &Failure{Changed: []string{"a/x.py"}}},
		}},
	})
	if got, want := paths(sel.Loop), []string{"a/x.py", "a/test_x.py", "b/test_past.py"}; !slices.Equal(got, want) {
		t.Errorf("loop = %v, want %v", got, want)
	}
}

// TestSelectNeverPicks pins what docs/repo-settings.md says is never selected,
// not even when the change edits it, until a report names it.
func TestSelectNeverPicks(t *testing.T) {
	never := []string{"a/testdata/d_test.go", "vendor/v_test.go", "node_modules/n.test.js", ".x/h_test.go", "a/run_test.sh"}
	req := Request{Dir: checkout(t, append(never, "a/x_test.go")...), Changed: append(never, "a/x_test.go"), LoopBudget: time.Hour, FinalBudget: time.Hour}
	if got := paths(run(t, nil, req).End); !slices.Equal(got, []string{"a/x_test.go"}) {
		t.Errorf("end = %v", got)
	}
	req.Registry = Registry{Files: map[string]Entry{"a/run_test.sh": took(1)}}
	if got := paths(run(t, nil, req).End); !slices.Equal(got, []string{"a/run_test.sh", "a/x_test.go"}) {
		t.Errorf("end = %v, want the reported file too", got)
	}
}

func TestSelectModelFails(t *testing.T) {
	root := checkout(t, "a/x.go", "a/x_test.go", "a/y_test.go", "b/z_test.go")
	req := Request{Dir: root, Changed: []string{"a/x.go"}, LoopBudget: time.Hour, FinalBudget: time.Hour}
	for name, m := range map[string]Model{
		"error": func(context.Context, string, string) (Answer, error) {
			return Answer{CostUSD: 0.5}, errors.New("over the cap")
		},
		"prose": func(context.Context, string, string) (Answer, error) {
			return Answer{Text: "run everything", CostUSD: 0.5}, nil
		},
		"none": nil,
	} {
		sel := run(t, m, req)
		if got := paths(sel.End); !slices.Equal(got, []string{"a/x_test.go"}) || sel.Total != 3 {
			t.Errorf("%s: end = %v, total %d", name, got, sel.Total)
		}
		if m != nil && sel.CostUSD != 0.5 {
			t.Errorf("%s: cost = %v", name, sel.CostUSD)
		}
	}
	req.Changed = []string{"README.md"}
	if sel := run(t, nil, req); len(sel.Loop)+len(sel.End) != 0 || sel.Total != 3 {
		t.Errorf("empty = %+v", sel)
	}
}

func TestSelectWalksTree(t *testing.T) {
	var files []string
	for i := range batchSize + 1 {
		files = append(files, "big/f"+strconv.Itoa(i)+"_test.go")
	}
	files = append(files, "other/o_test.go")
	root := checkout(t, files...)
	var batches []int
	m := func(_ context.Context, _, prompt string) (Answer, error) {
		var p modelPrompt
		if err := json.Unmarshal([]byte(prompt), &p); err != nil {
			t.Fatal(err)
		}
		if len(p.Dirs) > 0 {
			if len(p.Dirs) != 2 || p.Dirs[0].Summary != "the big one" {
				t.Errorf("dirs = %+v", p.Dirs)
			}
			return Answer{Text: `{"dirs":["big","nowhere","big"]}`}, nil
		}
		batches = append(batches, len(p.Files))
		var picks []string
		for _, f := range p.Files {
			if path.Dir(f.Path) != "big" || strings.TrimSpace(f.Path) == "" {
				t.Errorf("listed %q", f.Path)
			}
		}
		picks = append(picks, `{"path":"`+p.Files[0].Path+`","likelihood":0.5}`, `{"path":"other/o_test.go","likelihood":1}`)
		return Answer{Text: `{"picks":[` + strings.Join(picks, ",") + `]}`}, nil
	}
	sel := run(t, m, Request{Dir: root, LoopBudget: time.Hour, FinalBudget: time.Hour,
		Registry: Registry{Dirs: map[string]Summary{"big": {Text: "the big one"}}}})
	if !slices.Equal(batches, []int{batchSize, 1}) || len(sel.Loop) != 2 {
		t.Errorf("batches = %v, loop = %v", batches, paths(sel.Loop))
	}
}

// A file the previous run failed comes first among rule 3's, registry or not.
func TestSelectPreviousFailures(t *testing.T) {
	root := checkout(t, "x.go", "failed.sh", "past_test.go", "flaky_test.go")
	sel := run(t, nil, Request{
		Dir: root, Changed: []string{"x.go"}, Failed: []string{"failed.sh", "gone.sh", "../out.sh", "flaky_test.go"},
		LoopBudget: 6 * time.Second, FinalBudget: time.Minute,
		Registry: Registry{Files: map[string]Entry{
			"past_test.go":  {Durations: []float64{5}, LastFailure: &Failure{Changed: []string{"x.go"}}},
			"flaky_test.go": {FlakyMarks: []bool{true}},
		}},
	})
	if got := paths(sel.Loop); !slices.Equal(got, []string{"failed.sh"}) || sel.Loop[0].Rule != 3 {
		t.Errorf("loop = %+v", sel.Loop)
	}
	if got := paths(sel.End); !slices.Equal(got, []string{"failed.sh", "past_test.go"}) {
		t.Errorf("end = %v", got)
	}
}

// One batch's unusable answer costs that batch; a refused call costs rule 4.
func TestSelectUnusableBatch(t *testing.T) {
	var files []string
	for i := range batchSize + 5 {
		files = append(files, fmt.Sprintf("d/f%03d_test.go", i))
	}
	root := checkout(t, files...)
	last := files[len(files)-1]
	for name, tc := range map[string]struct {
		err  error
		want []string
	}{"unusable": {nil, []string{last}}, "refused": {errors.New("budget"), nil}} {
		calls := 0
		sel := run(t, func(context.Context, string, string) (Answer, error) {
			switch calls++; calls {
			case 1:
				return Answer{Text: `{"dirs":["d"]}`, CostUSD: 1}, nil
			case 2:
				return Answer{Text: `{"picks":[{"path":`, CostUSD: 1}, tc.err
			}
			return Answer{Text: `{"picks":[{"path":"` + last + `","likelihood":1}]}`, CostUSD: 1}, nil
		}, Request{Dir: root, LoopBudget: time.Hour, FinalBudget: time.Hour})
		if got := paths(sel.Loop); !slices.Equal(got, tc.want) || (len(sel.Shown) == len(files)) != (tc.err == nil) {
			t.Errorf("%s: loop %v, shown %d, calls %d", name, got, len(sel.Shown), calls)
		}
	}
}
