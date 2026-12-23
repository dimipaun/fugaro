package cli

//fugaro:labels update

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// listsLocalYAML is an installation at 0.41.x: every list the release strips,
// and one other secret's list it keeps.
const listsLocalYAML = `version: 1
name: aurora
gcp_project: aurora-gcp
region: us-east5
runs_bucket: fugaro-runs-aurora-gcp
claude_accounts:
  ada: { allow_data_to: [acme/api] }
providers:
  deepseek:
    kind: anthropic-compat
    base_url: https://api.deepseek.com/anthropic
    auth: bearer
    secret: deepseek-key
    models: [deepseek-chat]
    allow_data_to: [acme/api]
project_secrets:
  claude-oauth-token: { allow_data_to: [acme/api] }
  anthropic-api-key: { allow_data_to: [acme/*] }
repos:
  acme/api: {}
`

func stripRig(t *testing.T, yaml string) (*initEngine, string, *bytes.Buffer) {
	t.Helper()
	e, path, out := routingMigrateRig(t, routingMigrateRepoYAML)
	e.lc = parseLocalConfig(t, yaml)
	return e, path, out
}

func TestUpdateStripsCredentialLists(t *testing.T) {
	e, path, out := stripRig(t, listsLocalYAML)
	convergeTail(t, e, path, nil)
	got := string(readFile(t, path))
	for _, gone := range []string{"allow_data_to: [acme/api]", "admit"} {
		if strings.Contains(got, gone) {
			t.Errorf("the config still carries %q:\n%s", gone, got)
		}
	}
	if !strings.Contains(out.String(), "removed 3 credential lists: every account, provider and chain source serves every admitted repository") {
		t.Errorf("the update does not say what it removed:\n%s", out)
	}
}

func TestUpdateKeepsOtherSecretLists(t *testing.T) {
	e, path, _ := stripRig(t, listsLocalYAML)
	convergeTail(t, e, path, nil)
	lc := parseLocalConfigBytes(t, readFile(t, path))
	if got := lc.ProjectSecrets["anthropic-api-key"].AllowDataTo; len(got) != 1 || got[0] != "acme/*" {
		t.Errorf("anthropic-api-key's list is %v, want [acme/*]", got)
	}
}

func TestUpdateStripIsIdempotent(t *testing.T) {
	e, path, _ := stripRig(t, listsLocalYAML)
	convergeTail(t, e, path, nil)
	once := readFile(t, path)
	second, _, out := stripRig(t, listsLocalYAML)
	second.lc = parseLocalConfigBytes(t, once)
	convergeTail(t, second, path, once)
	if !bytes.Equal(once, readFile(t, path)) || strings.Contains(out.String(), "removed") {
		t.Errorf("the second update changed the config or reported a removal:\n%s", out)
	}
}

// TestUpdateConvergesTheNodeInOneRun: an installation at 0.41.x publishes the
// reach its lists derive in the update's own run, and the tail then removes the
// lists, so a second publish from the stripped file leaves the node as it is.
func TestUpdateConvergesTheNodeInOneRun(t *testing.T) {
	fakeTerminal(t) // a changed or newly derived member needs a terminal (D4845)
	f := publishFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{yes: true})
	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("the update refused the publish: %v\n%s", err, out)
	}
	first := nodeJSON(t, f, projectpolicy.PathShared())
	if len(publishedPolicy(t, f).Accounts["ada"].Reach()) == 0 {
		t.Fatalf("the node carries no reach for ada: %s", first)
	}
	h.s.e.migrateRouting(&initflow.Result{})
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if n := lc.StripCredentialLists(); n != 0 {
		t.Errorf("the tail left %d lists in the config", n)
	}
	h2 := newMigrationRig(t, f, &initOptions{yes: true})
	if out, err := h2.apply(t, true); err != nil {
		t.Fatalf("the second update refused: %v\n%s", err, out)
	}
	if again := nodeJSON(t, f, projectpolicy.PathShared()); again != first {
		t.Errorf("the node moved on the second update:\n%s\n%s", first, again)
	}
}

// TestAgentUpdateOnAManagedProjectConverges: the strip is a step of the local
// file, so an agent's session on a managed project removes the lists in the
// same update, with no step left for the owner.
func TestAgentUpdateOnAManagedProjectConverges(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	r.appendConfig(t, "claude_accounts:\n  ada: { allow_data_to: [acme/app] }\n")
	r.save(t)
	registerInstallation(t, r.initRig)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut + newestLog(t, "update")
	if err != nil && !strings.Contains(s, "left for you") {
		t.Fatalf("an agent's update failed with something other than the steps it leaves for the owner: %v\n%s", err, s)
	}
	lc, lerr := localcfg.Load(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml"))
	if lerr != nil {
		t.Fatal(lerr)
	}
	if got := lc.ClaudeAccounts["ada"].AllowDataTo; len(got) != 0 {
		t.Errorf("the account's list is still %v after the agent's update\n%s", got, s)
	}
}
