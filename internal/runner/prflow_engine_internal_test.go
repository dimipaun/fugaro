package runner

import (
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// engineRun is a finished run whose record carries a rigor block and, when name
// is non-empty, an engine block, as the runner writes them.
func engineRun(name, from string) *run {
	rec := &runstore.Record{
		RunID: "20261024-120000-3bb2",
		Rigor: &runstore.RigorRecord{Level: rigor.Critical, From: rigor.FromRepo},
	}
	if name != "" {
		rec.Engine = &runstore.EngineRecord{Name: name, From: from}
	}
	return &run{rec: rec, spec: &task.Spec{Repo: "acme/app"},
		d: Deps{Now: func() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) }}}
}

// TestStatusLineCarriesEngine: the status section names the engine the run ran
// under and the layer that chose it, right beside the rigor part (docs/engines
// T8, D4132), so a reader of the pull request meets both axes on one line.
func TestStatusLineCarriesEngine(t *testing.T) {
	r := engineRun("V8", "repo")
	got := r.finalSection(true, "", nil)
	line, _, _ := strings.Cut(got, "\n")
	const want = "**Ready for review** · rigor: critical (repo) · engine: V8 (repo) · no test run yet · finished 2026-10-24 12:00Z"
	if line != want {
		t.Errorf("the status line is\n%q\nwant\n%q", line, want)
	}
}

// TestStatusLineWithoutEngineIsUnchanged: a record with no engine block writes
// the status line it wrote before the field existed, byte for byte (docs/engines
// T8), so a project with no catalog reads exactly as it did.
func TestStatusLineWithoutEngineIsUnchanged(t *testing.T) {
	r := engineRun("", "")
	if p := r.enginePart(); p != "" {
		t.Errorf("a record with no engine produced %q", p)
	}
	got := r.finalSection(true, "", nil)
	line, _, _ := strings.Cut(got, "\n")
	const want = "**Ready for review** · rigor: critical (repo) · no test run yet · finished 2026-10-24 12:00Z"
	if line != want {
		t.Errorf("the status line changed:\n%q\nwant\n%q", line, want)
	}
}
