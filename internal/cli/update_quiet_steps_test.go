package cli

//fugaro:labels update

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/runindex"
)

// drawSummary makes e a run that ends on the summary block, with its log.
func drawSummary(e *initEngine, out *strings.Builder) *fakeSink {
	sink := &fakeSink{}
	e.r.rep = report.New(report.Options{Out: out, Getenv: func(string) string { return "" }, NoColor: true,
		Sink: sink, QuietUnchanged: true, NoClosingLine: true})
	e.r.repLog = sink
	return sink
}

func wantTail(t *testing.T, e *initEngine, warned bool) {
	t.Helper()
	if len(e.tailResults) != 1 || e.tailResults[0].State != initflow.Done || e.tailResults[0].Warned != warned {
		t.Errorf("tail results = %+v, want one unchanged step, warned = %v", e.tailResults, warned)
	}
}

func TestLayerRoutingOfferIsANextItem(t *testing.T) {
	t.Chdir(repoCheckout(t, githubOrigin, retiredCraftAccessYAML))
	e, _, sink := owingEngine(t)

	e.tailStep(layerRoutingStep, func() { e.rewriteLayerRouting(theUpdateLeavesTheRemoval(t.Context())) })

	wantTail(t, e, false)
	want := []string{"acme/app: " + repoNoticeYAMLFile + ": " + layerRoutingEdit + " (diff in the log)"}
	if !slices.Equal(e.r.owed, want) {
		t.Errorf("owed = %q, want %q", e.r.owed, want)
	}
	if !strings.Contains(sink.String(), retiredCraftAccessDiff) {
		t.Errorf("the log holds no diff:\n%s", sink)
	}
}

func TestOrchestratorSizeIsAWarning(t *testing.T) {
	e, out, db, _, _ := reindexStepEngine(t)
	drawSummary(e, out)
	e.c = &infra.Clients{}
	e.lc.User = "someone@example.invalid"
	id, err := orchestratorID(t.Context(), e.lc)
	if err != nil {
		t.Fatal(err)
	}
	s := orchestratorSizeNode(t, orchestrator.MaxStateBytes*92/100)
	s.AgentID = id
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	path, err := orchestrator.PathState(id)
	if err != nil {
		t.Fatal(err)
	}
	db.Set(path, json.RawMessage(raw))

	e.tailStep("Checking the orchestrator state's size", func() { e.reportOrchestratorSize(context.Background()) })

	wantTail(t, e, true)
	if len(e.r.res.Warnings) != 1 || !strings.Contains(e.r.res.Warnings[0], orchestratorSizeFix) {
		t.Errorf("warnings = %q", e.r.res.Warnings)
	}
}

func TestHeldRunIndexIsUnchanged(t *testing.T) {
	e, out, db, _, fs := reindexStepEngine(t)
	sink := drawSummary(e, out)
	seedIndexRuns(t, e.lc, appSlug, 2)
	seedIncompleteIndex(t, fs)
	at := time.Now().UTC()
	db.Set(runindex.PathLease, map[string]any{
		"holder": "fugaro-history-abc", "at": at, "expires_at": at.Add(30 * time.Minute),
	})

	e.tailStep("Rebuilding the run index", func() { e.reindexRunIndex(context.Background()) })

	wantTail(t, e, false)
	for _, want := range []string{"rebuilding from the runs bucket", "holds the index"} {
		if !strings.Contains(sink.String(), want) {
			t.Errorf("the log lacks %q:\n%s", want, sink)
		}
	}
}
