package cli

//fugaro:labels repo

import (
	"slices"
	"strings"
	"testing"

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
