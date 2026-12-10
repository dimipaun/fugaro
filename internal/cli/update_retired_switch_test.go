package cli

//fugaro:labels update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A config an un-updated machine still holds carries the retired
// credentials_service_ready on its repositories: one `fugaro update` loads it
// and writes the entry without the key, and a second changes nothing.
func TestUpdateDropsTheRetiredRepoSwitchAndRepeatsToNothing(t *testing.T) {
	r := newGrantRig(t)
	stubSelfCommand(t)
	stubIdentityProbe(t, signedAs(grantSigner))
	stubQueuedExecutions(t, 0)
	cfg := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", "aurora.yaml")
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	const entry = "    acme/sandbox:\n        provider: bitbucket\n"
	old := strings.Replace(string(b), entry, "    acme/sandbox:\n        credentials_service_ready: false\n        provider: bitbucket\n", 1)
	if old == string(b) {
		t.Fatal("the rig's repos entry is not the one this rewrites")
	}
	if err := os.WriteFile(cfg, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}

	convergeOn(t, r, []string{"policy-rules-skew"})
	first := readFileString(t, cfg)
	if strings.Contains(first, "credentials_service_ready") {
		t.Fatalf("one update left the retired key in the config:\n%s", first)
	}

	if _, errOut, err := executeStdin(t, "aurora\n", "update"); err != nil {
		t.Fatalf("the repeat update failed: %v\n%s", err, errOut)
	}
	second := readFileString(t, cfg)
	if got, want := reposBlock(second), reposBlock(first); got != want {
		t.Errorf("a repeat update changed the repositories:\n%s", lineDiff(want, got))
	}
}

// reposBlock is the top-level repos mapping of a config document.
func reposBlock(doc string) string {
	_, rest, _ := strings.Cut(doc, "\nrepos:\n")
	var out []string
	for _, l := range strings.Split(rest, "\n") {
		if l != "" && l[0] != ' ' {
			break
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}
