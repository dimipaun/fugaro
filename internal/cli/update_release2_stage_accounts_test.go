package cli

//fugaro:labels update

import (
	"encoding/json"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// TestUpdateRetiresStageAccountsAtRelease2: an installation whose node carries
// release 1's routing table and whose local config still names stage accounts
// converges in one `fugaro update`. The publish empties claude_account_stages
// (X3) while the run's config still states them, and the read-back must not
// count a retired member as drift, or update stops at the policy for good.
func TestUpdateRetiresStageAccountsAtRelease2(t *testing.T) {
	node := v7NodeWithAccounts()
	node["claude_account_stages"] = map[string]any{"review": "team-a", "adversarial": "team-a"}
	node["model_routing"] = map[string]any{
		"entries": []any{map[string]any{
			"match": "claude-*",
			"chain": []any{map[string]any{"kind": "anthropic"}},
		}},
	}
	r := newConvergeRig(t, node)
	r.appendConfig(t, "claude_accounts:\n"+
		"  team-a: { allow_data_to: [dimipaun/fugaro] }\n"+
		"  team-b: { allow_data_to: [dimipaun/fugaro] }\n"+
		"default_claude_account: team-a\nstages:\n"+
		"  review: { claude_account: team-a }\n"+
		"  adversarial: { claude_account: team-a }\n"+
		"credentials:\n"+
		"  - { name: team-a, type: claude-oauth }\n"+
		"  - { name: team-b, type: claude-oauth }\n"+
		"pools:\n"+
		"  - { name: pa, members: [team-a], owner: owner@example.com }\n"+
		"  - { name: pb, members: [team-b], owner: owner@example.com }\n")
	registerInstallation(t, r.initRig)
	convergeOn(t, r, nil)

	raw, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := projectpolicy.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.ClaudeAccountStages) != 0 {
		t.Errorf("claude_account_stages = %v on the node, want release 2's empty member", p.ClaudeAccountStages)
	}
	if p.ModelRouting == nil || p.ModelRouting.MigratedRelease != 2 {
		t.Errorf("model_routing = %+v, want release 2's marker", p.ModelRouting)
	}
	written := parseLocalConfigBytes(t, readJoined(t, installationConfigPath()))
	if len(written.ClaudeAccountStages) != 0 {
		t.Errorf("the local config still states stages %v, so the next update would publish again", written.ClaudeAccountStages)
	}
	if written.DefaultClaudeAccount != "team-a" {
		t.Errorf("default_claude_account = %q, want team-a kept", written.DefaultClaudeAccount)
	}
	// A second update publishes nothing: the file and the node agree.
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("the second fugaro update stopped at %s:\n%s\n%s", stoppedStage(out), out, errOut)
	}
	again, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(raw) {
		t.Errorf("the second update rewrote the node:\n%s", lineDiff(string(raw), string(again)))
	}
}
