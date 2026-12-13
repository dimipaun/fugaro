package cli

//fugaro:labels runs,diagnose

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/runview"
)

// engineRow is a row with the engine a run ran under, as runview.Join hands it
// over: the name alone (docs/engines B3), "" for a run that resolved none.
func engineRow(run, engine string) runview.Row {
	return runview.Row{Run: run, Status: "succeeded", Engine: engine}
}

// TestRunsLsEngineColumn: the human listing shows the engine the run ran under
// (docs/engines T8, D4132) -- "-" for a run that resolved none -- and no column
// at all when no listed run has one, so a listing of runs from before the field
// looks exactly as it did. --json carries the name on the row, absent for a run
// that resolved none, so the console reads one field rather than recomputing it.
func TestRunsLsEngineColumn(t *testing.T) {
	rows := []runview.Row{
		engineRow("acme-app/20261007-100000-1111", "V8"),
		engineRow("acme-app/20261007-110000-2222", ""),
	}
	var b strings.Builder
	if err := printRows(&b, "aurora", rows, nil, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Runs []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal([]byte(b.String()), &doc); err != nil {
		t.Fatalf("%v\n%s", err, b.String())
	}
	if doc.Runs[0]["engine"] != "V8" {
		t.Errorf("the first run's engine = %v", doc.Runs[0]["engine"])
	}
	if _, present := doc.Runs[1]["engine"]; present {
		t.Errorf("a run that resolved none names the field: %v", doc.Runs[1]["engine"])
	}

	// No listed run has an engine: the column is not there.
	b.Reset()
	if err := printRows(&b, "aurora", []runview.Row{engineRow("acme-app/20261007-100000-1111", "")}, nil, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "ENGINE") {
		t.Fatalf("no engine, yet an ENGINE column:\n%s", b.String())
	}

	// One row has an engine, so the column appears and the other row shows "-".
	b.Reset()
	if err := printRows(&b, "aurora", rows, nil, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, "ENGINE") {
		t.Fatalf("no ENGINE column:\n%s", out)
	}
	line := func(run string) string {
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, run) {
				return strings.TrimRight(l, " ")
			}
		}
		return ""
	}
	if got := line("1111"); !strings.HasSuffix(got, "V8") {
		t.Errorf("a run with an engine: %q", got)
	}
	if got := line("2222"); !strings.HasSuffix(got, "-") {
		t.Errorf("a run that resolved none: %q", got)
	}
}

// TestDiagnoseEngineLine: the diagnosis names the engine the run ran under,
// right under the mode it ran at (docs/engines T8, D4132) -- and no line at all
// for a run that resolved none, so a project with no catalog reads as before.
func TestDiagnoseEngineLine(t *testing.T) {
	var b strings.Builder
	if err := printDiagnosis(&b, &Diagnosis{Row: runview.Row{Run: "a/b", Status: "succeeded"}}, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "Engine:") {
		t.Fatalf("a run that resolved none printed an engine line:\n%s", b.String())
	}

	b.Reset()
	if err := printDiagnosis(&b, &Diagnosis{Row: engineRow("a/b", "V8")}, false); err != nil {
		t.Fatal(err)
	}
	if out := b.String(); !strings.Contains(out, "Engine:   V8\n") {
		t.Errorf("the engine line is missing:\n%s", out)
	}
}
