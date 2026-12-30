package cli

//fugaro:labels orchestrator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// An installation of the release before #7364 has one queue. The update moves
// it to the person who ran it, with a run of it in flight, and leaves a named
// orchestrator and the shared backlog alone.
func TestUpdateMovesTheProjectsQueue(t *testing.T) {
	r := newConvergeRig(t, v3Node(nil))
	state := func(id, doc string) {
		t.Helper()
		path, err := orchestrator.PathState(id)
		if err != nil {
			t.Fatal(err)
		}
		r.db.Set(path, json.RawMessage(strings.Replace(doc, `"agent_id":"aurora"`, `"agent_id":"`+id+`"`, 1)))
	}
	old := residentNode(t, orchestratorTestNow, [2]string{"wi-1", residentLaunchRun})
	state(orchestratorTestProject, old)
	state(namedOrchestratorID, old)

	out := convergeOn(t, r, []string{"policy-rules-skew", "policy-older-than-binary", "repo-plugin-pin"})

	const mine = orchestratorTestProject + "~test-example-com"
	if !strings.Contains(out, "moved 1 item(s) from the project's old queue to yours ("+mine+")") ||
		!strings.Contains(out, "1 of them were approved by somebody else") {
		t.Errorf("the update does not say what moved:\n%s", out)
	}
	tree := objectOf(t, orchestratorSubtree(t, r.db))
	node := func(id string) map[string]any { n, _ := tree[id].(map[string]any); return n }
	if node(orchestratorTestProject)["state"] != nil {
		t.Error("the old queue still stands")
	}
	if node(namedOrchestratorID)["state"] == nil {
		t.Error("the named orchestrator's queue moved")
	}
	raw, _ := json.Marshal(node(mine)["state"])
	s, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatalf("the moved queue does not read: %v\n%s", err, raw)
	}
	if w, ok := s.Item("wi-1"); !ok || w.RunID != residentLaunchRun || w.Approved == nil || w.Approved.By != "owner" || len(s.Intents) != 1 {
		t.Errorf("the item, its run or its approval did not move whole: %+v", s)
	}
}
