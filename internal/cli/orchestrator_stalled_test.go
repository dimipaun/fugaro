package cli

//fugaro:labels orchestrator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// orchestrator_stalled_test.go is SF5 of docs/stalled-pr-follow-up (D3625): the
// stop the daemon records is said where a person and a reader look — in the
// orchestrator's own state print and in the document `fugaro orchestrator
// state --json` prints. That document is the one a consumer reads the node by,
// so a stopped pull request's line must be on it and not only in the fenced
// summary's prose.

// stalledStopLine is the line SF4 writes on a stopped item, built the way
// stalledStopNote builds it: the pull request, why the rule stopped it, the
// class of each attempt and the setting a person changes.
const stalledStopLine = "stopped: pull request 42 is stalled and will not be tried again; same_class; " +
	"attempts failed verify_timeout, verify_timeout; change workflows.*.timeouts.verify"

// TestStatusNamesAStoppedPullRequest: one line per stopped pull request, in
// both the state print and its document, naming the class of each attempt and
// the one setting to change.
func TestStatusNamesAStoppedPullRequest(t *testing.T) {
	f := newOrchestratorFixture(t)
	stopped := shardItem("wi-1", "the stalled work", "small")
	stopped.Phase = orchestrator.PhaseFailed
	stopped.Note = stalledStopLine
	seedOrchestratorShard(t, f, orchestratorPath(t, orchestrator.StateNode), stopped)

	// The print a person reads names the pull request and what to change: the
	// stopped item's own note is the line (internal/orchestrator.Summarize).
	out, _, err := runOrchestrator(t, "", "orchestrator", "state", "--brief")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"pull request 42", "verify_timeout", "workflows.*.timeouts.verify"} {
		if !strings.Contains(out, want) {
			t.Errorf("the state print does not name %q:\n%s", want, out)
		}
	}

	// The document carries the same line on the item, so a consumer reads the
	// stop off `state --json` instead of parsing the capped summary.
	doc, _, err := runOrchestrator(t, "", "orchestrator", "state", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, doc)
	}
	orchestratorDocMatchesSchema(t, doc)
	var got struct {
		Items []struct {
			ID   string `json:"id"`
			Note string `json:"note"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(doc), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 {
		t.Fatalf("the document lists %d items, want the one stopped item", len(got.Items))
	}
	if got.Items[0].ID != "wi-1" {
		t.Fatalf("the item reads %+v", got.Items[0])
	}
	for _, want := range []string{"pull request 42", "verify_timeout", "workflows.*.timeouts.verify"} {
		if !strings.Contains(got.Items[0].Note, want) {
			t.Errorf("the item's note is %q and does not name %q", got.Items[0].Note, want)
		}
	}
}
