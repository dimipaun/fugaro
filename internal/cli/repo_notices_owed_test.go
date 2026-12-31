package cli

//fugaro:labels repo

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
)

// owingEngine is a checkout engine whose run ends on the summary block.
func owingEngine(t *testing.T) (*initEngine, *syncBuf, *fakeSink) {
	t.Helper()
	e, out := checkoutEngine(t, nil)
	sink := &fakeSink{}
	e.r.rep = report.New(report.Options{Out: out, Getenv: func(string) string { return "" }, NoColor: true,
		Sink: sink, QuietUnchanged: true, NoClosingLine: true})
	e.r.repLog = sink
	return e, out, sink
}

func v1Checkout(t *testing.T) {
	t.Helper()
	t.Chdir(repoCheckout(t, githubOrigin, refreshYAML))
	stampAnswers(t, v1Deprecation())
}

func TestRepoNoticeIsANextItem(t *testing.T) {
	v1Checkout(t)
	e, out, sink := owingEngine(t)
	e.lc.Budget = &localcfg.Budget{RTDBURL: "https://example.invalid/"}

	e.noticeRepoValues(t.Context())

	if want := []string{"acme/app: " + v1Notice()}; !slices.Equal(e.r.owed, want) {
		t.Errorf("owed = %q, want %q", e.r.owed, want)
	}
	line := "acme/app: " + string(initflow.RepoNeedsYou) + ": " + v1Notice()
	if !strings.Contains(sink.String(), line) || strings.Contains(out.String(), line) {
		t.Errorf("the full line belongs in the log alone:\nlog:\n%s\nscreen:\n%s", sink, out)
	}
}

func TestSameEditIsOneNextItem(t *testing.T) {
	e, _, sink := owingEngine(t)
	var lines []initflow.RepoLine
	for _, r := range []string{"a/1", "a/2", "a/3", "a/4", "a/5"} {
		lines = append(lines, newRepoLine(r, initflow.RepoNeedsYou, "fugaro.yaml: edit it"))
	}
	lines = append(lines, newRepoLine("a/6", initflow.RepoNeedsYou, "another edit"))

	e.oweRepoLines(lines)

	want := []string{"a/1, a/2, a/3 and 2 more: fugaro.yaml: edit it", "a/6: another edit"}
	if !slices.Equal(e.r.owed, want) {
		t.Errorf("owed = %q, want %q", e.r.owed, want)
	}
	if !strings.Contains(sink.String(), "a/5: ") {
		t.Errorf("a repository's own line is missing from the log:\n%s", sink)
	}
}

func TestNoticeStepIsUnchanged(t *testing.T) {
	v1Checkout(t)
	e, _, _ := owingEngine(t)
	e.lc.Budget = &localcfg.Budget{RTDBURL: "https://example.invalid/"}

	e.tailStep("Naming", func() { e.noticeRepoValues(t.Context()) })

	if len(e.tailResults) != 1 || e.tailResults[0].State != initflow.Done || e.tailResults[0].Warned {
		t.Errorf("tail results = %+v, want one unchanged step", e.tailResults)
	}
}

func TestPlanOnlyStillPrintsNotices(t *testing.T) {
	v1Checkout(t)
	e, out, _ := owingEngine(t)
	e.lc.Budget = &localcfg.Budget{RTDBURL: "https://example.invalid/"}
	e.r.o.planOnly = true

	e.noticeRepoValues(t.Context())

	if !strings.Contains(out.String(), v1Notice()) || len(e.r.owed) != 0 {
		t.Errorf("owed = %q, output:\n%s", e.r.owed, out)
	}
}

const suggestsAHold = `to keep new runs from starting meanwhile: fugaro project hold --reason "upgrading"`

// holdAdvice runs the notices step against a database that holds node at
// config/hold, and is what it owes about holds.
func holdAdvice(t *testing.T, node any) (*initEngine, *syncBuf, []string) {
	t.Helper()
	e, out, _ := owingEngine(t)
	db := gcpfake.NewRTDB(t)
	db.Set(budget.PathHold, node)
	e.lc.Budget = &localcfg.Budget{RTDBURL: db.URL}
	e.lc.Endpoints.NoAuth = true
	e.noticeRepoValues(t.Context())
	if got := db.Value(budget.PathHold); !reflect.DeepEqual(got, node) {
		t.Errorf("the update wrote the hold: %v, want %v", got, node)
	}
	var said []string
	for _, l := range e.r.owed {
		if strings.Contains(l, "hold") {
			said = append(said, l)
		}
	}
	return e, out, said
}

func TestUpdateSuggestsAHold(t *testing.T) {
	v1Checkout(t)
	e, out, said := holdAdvice(t, nil)
	if !slices.Equal(said, []string{suggestsAHold}) || e.r.owed[len(e.r.owed)-1] != suggestsAHold || strings.Contains(out.String(), suggestsAHold) {
		t.Errorf("owed = %q, want the suggestion once, last and in the summary alone:\n%s", e.r.owed, out)
	}
	e.r.owed, e.r.o.planOnly = nil, true
	e.noticeRepoValues(t.Context())
	if strings.Count(out.String(), suggestsAHold+"\n") != 1 || len(e.r.owed) != 0 {
		t.Errorf("a run with no summary prints it:\n%s", out)
	}
}

func TestUpdateRemindsToLift(t *testing.T) {
	t.Chdir(repoCheckout(t, githubOrigin, refreshYAML))
	_, _, said := holdAdvice(t, map[string]any{"global": map[string]any{"on": true}})
	if want := []string{"new runs are still on hold; when you are done: fugaro project hold --lift"}; !slices.Equal(said, want) {
		t.Errorf("said %q, want %q", said, want)
	}
}

func TestUpdateSaysNothingAboutHolds(t *testing.T) {
	held := map[string]any{"global": map[string]any{"on": true}}
	for name, tc := range map[string]struct {
		left bool
		node any
	}{
		"nothing left, no hold":            {false, nil},
		"nothing left, a repository's":     {false, map[string]any{"repos": map[string]any{appSlug: map[string]any{"on": true}}}},
		"nothing left, the hold has ended": {false, map[string]any{"global": map[string]any{"on": false}}},
		"repositories left, held":          {true, held},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.left {
				v1Checkout(t)
			} else {
				t.Chdir(repoCheckout(t, githubOrigin, refreshYAML))
			}
			if e, _, said := holdAdvice(t, tc.node); len(said) != 0 || (len(e.r.owed) > 0) != tc.left {
				t.Errorf("owed = %q", e.r.owed)
			}
		})
	}
	t.Run("the holds cannot be read", func(t *testing.T) {
		(&holdReads{fail: true}).use(t)
		v1Checkout(t)
		if _, _, said := holdAdvice(t, nil); len(said) != 0 {
			t.Errorf("said %q", said)
		}
	})
}
