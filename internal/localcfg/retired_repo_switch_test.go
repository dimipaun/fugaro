package localcfg

import (
	"strings"
	"testing"
)

// A file an un-updated machine still holds names the retired switch on its
// repositories: it loads, the entry keeps everything else, and the key is gone
// from what the next write produces.
func TestARetiredRepoSwitchLoadsAndIsDroppedOnTheNextWrite(t *testing.T) {
	in := "version: 3\nname: aurora\ngcp_project: aurora-prod\nregion: us-east5\nruns_bucket: aurora-runs\nrepos:\n  acme/web: { provider: github, workflows: [web], credentials_service_ready: true }\n  acme/api: { provider: github, workflows: [api], credentials_service_ready: false }\n"
	c, err := Parse([]byte(in))
	if err != nil {
		t.Fatalf("a file carrying the retired credentials_service_ready did not load: %v", err)
	}
	if c.Repos["acme/web"].Provider != "github" || len(c.Repos["acme/api"].Workflows) != 1 {
		t.Fatalf("the entries lost more than the retired key: %+v", c.Repos)
	}
	out, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "credentials_service_ready") {
		t.Fatalf("the next write kept the retired key:\n%s", out)
	}
}

// A file an un-updated machine still holds names the retired per-repository
// claude_accounts: it loads, the entry keeps everything else, nothing reads the
// key, and it is gone from what the next write produces (D3806, T9). The count
// the update line prints is read off the bytes before the fold, because the
// parse cannot answer once the key is stripped.
func TestLocalConfigIgnoresRepoClaudeAccounts(t *testing.T) {
	in := "version: 3\nname: aurora\ngcp_project: aurora-prod\nregion: us-east5\nruns_bucket: aurora-runs\nrepos:\n  acme/web: { provider: github, workflows: [web], claude_accounts: [reviewer] }\n  acme/api: { provider: github, workflows: [api] }\n"
	c, err := Parse([]byte(in))
	if err != nil {
		t.Fatalf("a file carrying the retired claude_accounts did not load: %v", err)
	}
	if c.Repos["acme/web"].Provider != "github" || len(c.Repos["acme/web"].Workflows) != 1 {
		t.Fatalf("the entry lost more than the retired key: %+v", c.Repos)
	}
	out, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "claude_accounts") {
		t.Fatalf("the next write kept the retired key:\n%s", out)
	}
	if n := CountRetiredRepoAccounts([]byte(in)); n != 1 {
		t.Fatalf("CountRetiredRepoAccounts = %d, want 1: the one entry that named an account", n)
	}
}
