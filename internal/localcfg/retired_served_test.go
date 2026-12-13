package localcfg

import (
	"strings"
	"testing"
)

// TestRetiredServedKeysLoadAndDrop pins D3932's parser half: the per-repository
// served facts (`provider_keys_served`, `stage_account_served`) fed only a
// per-repository workflow spec no job deploys, so an older file that still
// writes them must load — the entry decode is strict — and lose both keys on
// its next write, the retiredRepoSwitchKey pattern.
func TestRetiredServedKeysLoadAndDrop(t *testing.T) {
	const doc = `version: 1
name: aurora
gcp_project: my-project
region: us-central1
runs_bucket: my-runs
repos:
  acme/web: { provider: github, base_branch: main, workflows: [web], provider_keys_served: true, stage_account_served: false }
`
	c, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("a file carrying the retired served keys did not load: %v", err)
	}
	entry, ok := c.Repos["acme/web"]
	if !ok {
		t.Fatalf("repos = %v, want the acme/web entry", c.Repos)
	}
	// The fold touches the retired keys alone: every other field survives.
	if entry.Provider != "github" || entry.BaseBranch != "main" || len(entry.Workflows) != 1 || entry.Workflows[0] != "web" {
		t.Errorf("the fold changed the entry: %+v", entry)
	}
	out, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"provider_keys_served", "stage_account_served"} {
		if strings.Contains(string(out), key) {
			t.Errorf("the next write kept %s:\n%s", key, out)
		}
	}
}
