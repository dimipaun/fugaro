package runner_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// Only the input with an upstream pull request is waited on.
var waitsInputs = []task.PublicationInput{
	{Name: "lib-api", Version: "1.0-rc1", Run: "20260926-221530-a1b2", Repo: "acme/lib", PR: 7},
	{Name: "lib-core", Version: "2.0", Run: "20260926-221530-c3d4"},
}

const waitsLine = "Waits on: acme/lib#7 (publication lib-api 1.0-rc1)"

func waitsRun(t *testing.T, inputs []task.PublicationInput) (rec *runstore.Record, body, prompt string) {
	t.Helper()
	h := newHarness(t, testutil.FixtureFiles(t)["fugaro.yaml"], &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main",
		Workflow: "app", Task: "Add a feature", PublicationInputs: inputs})
	rec, err := h.run(t,
		func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			prompt = req.AppendSystemPrompt
			return implement("feature")(t, ctx, req)
		},
		review("ship", 0))
	mustReady(t, rec, err)
	return rec, onlyPR(t, h.provider).Body, prompt
}

func TestWaitsOnRecord(t *testing.T) {
	rec, _, _ := waitsRun(t, waitsInputs)
	want := []runstore.WaitsOn{{Repo: "acme/lib", PR: 7, Publication: "lib-api", Version: "1.0-rc1", Run: "20260926-221530-a1b2"}}
	if !reflect.DeepEqual(rec.WaitsOn, want) {
		t.Errorf("waits_on = %+v, want %+v", rec.WaitsOn, want)
	}
}

func TestWaitsOnFooter(t *testing.T) {
	_, body, _ := waitsRun(t, waitsInputs)
	if strings.Count(body, "Waits on: ") != 1 || !strings.Contains(body, waitsLine) {
		t.Errorf("body = %q, want one %q", body, waitsLine)
	}
}

func TestPublicationPromptForbidsChange(t *testing.T) {
	_, _, prompt := waitsRun(t, waitsInputs)
	const rule = "Never change this version or work around a check that refuses it; it is replaced once the upstream is released."
	if got := strings.Count(prompt, rule); got != len(waitsInputs) {
		t.Errorf("the rule is in the prompt %d times, want %d:\n%s", got, len(waitsInputs), prompt)
	}
}

// waitsRun already requires ready; a run with no inputs is the other side.
func TestWaitsOnOutcomeUnchanged(t *testing.T) {
	with, _, _ := waitsRun(t, waitsInputs)
	without, body, _ := waitsRun(t, nil)
	if with.Outcome != without.Outcome || without.WaitsOn != nil || strings.Contains(body, "Waits on:") {
		t.Errorf("outcome %s with, %s without; waits_on %+v; body %q", with.Outcome, without.Outcome, without.WaitsOn, body)
	}
}
