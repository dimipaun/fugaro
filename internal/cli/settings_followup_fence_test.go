package cli

//fugaro:labels settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// followupFence is a project whose node trusts one account, with a checkout of
// acme/app whose file carries repoExtra, and the process inside an agent
// session (project-wide-repo-keys D4031, R14).
func followupFence(t *testing.T, node map[string]any, repoExtra string) (f *budgetFixture, repoFile string) {
	t.Helper()
	noTerminal(t)
	for _, m := range agentMarkers {
		t.Setenv(m, "")
	}
	t.Setenv("CLAUDECODE", "1")
	f = settingsCloudFixture(t)
	if node != nil {
		f.db.Set(projectpolicy.PathShared(), node)
	}
	return f, settingsCheckout(t, f.dir, "acme/app", settingsRepoYAML(repoExtra)) + "/fugaro.yaml"
}

func followupFenceWrite(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, _, err := execute(t, append([]string{"settings"}, args...)...)
	return out, err
}

func followupFenceRefused(t *testing.T, err error, key string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "refusing "+key) {
		t.Errorf("want a refusal naming %s, got %v", key, err)
	}
}

func TestAgentSessionRefusedFollowupWideningEveryLayer(t *testing.T) {
	f, repoFile := followupFence(t, settingsCloudFollowupNode([]string{"1"}, false), "followup:\n  trusted:\n    - \"1\"\n")
	f.appendConfig(t, "followup:\n  trusted:\n    - \"1\"\n")
	before := readFileString(t, repoFile)
	localBefore := readFileString(t, os.Getenv("FUGARO_CONFIG"))
	for _, layer := range []string{"repo", "local"} {
		for _, args := range [][]string{
			{"set", "followup.trusted", "--add", "2", "--layer", layer, "--repo", "acme/app"},
			{"set", "followup.allow_public", "true", "--layer", layer, "--repo", "acme/app"},
		} {
			if layer == "local" {
				args = args[:len(args)-2]
			}
			_, err := followupFenceWrite(t, args...)
			followupFenceRefused(t, err, args[1])
		}
	}
	if readFileString(t, repoFile) != before || readFileString(t, os.Getenv("FUGARO_CONFIG")) != localBefore {
		t.Error("a refused write changed a file")
	}
}

func TestAgentSessionRefusedFollowupFallThroughUnset(t *testing.T) {
	// The file's own list is the narrower one: dropping it hands the decision
	// to the node's wider list.
	_, repoFile := followupFence(t, settingsCloudFollowupNode([]string{"1", "2"}, true), "followup:\n  trusted:\n    - \"1\"\n  allow_public: false\n")
	before := readFileString(t, repoFile)
	for _, key := range []string{"followup.trusted", "followup.allow_public"} {
		_, err := followupFenceWrite(t, "unset", key, "--layer", "repo", "--repo", "acme/app")
		followupFenceRefused(t, err, key)
	}
	if readFileString(t, repoFile) != before {
		t.Error("a refused unset changed the file")
	}
}

func TestAgentSessionRefusedFollowupPlainValue(t *testing.T) {
	_, repoFile := followupFence(t, nil, "")
	_, err := followupFenceWrite(t, "set", "followup.allow_public", "yes", "--layer", "repo", "--repo", "acme/app")
	followupFenceRefused(t, err, "followup.allow_public")
	if strings.Contains(readFileString(t, repoFile), "allow_public") {
		t.Error("the plain value landed")
	}
}

func TestAgentSessionRefusedFollowupUnreadableNode(t *testing.T) {
	_, repoFile := followupFence(t, map[string]any{"version": "not a number"}, "followup:\n  trusted:\n    - \"1\"\n")
	_, err := followupFenceWrite(t, "unset", "followup.trusted", "--layer", "repo", "--repo", "acme/app")
	followupFenceRefused(t, err, "followup.trusted")
	if !strings.Contains(readFileString(t, repoFile), "trusted") {
		t.Error("the unset landed with the node unread")
	}
}

func TestAgentSessionFollowupNarrowingLands(t *testing.T) {
	_, repoFile := followupFence(t, settingsCloudFollowupNode([]string{"1"}, false), "followup:\n  trusted:\n    - \"1\"\n    - \"2\"\n  allow_public: true\n")
	for _, args := range [][]string{
		{"set", "followup.trusted", "--remove", "2", "--layer", "repo", "--repo", "acme/app"},
		{"set", "followup.allow_public", "false", "--layer", "repo", "--repo", "acme/app"},
		{"unset", "followup.trusted", "--layer", "repo", "--repo", "acme/app"},
		{"unset", "followup.allow_public", "--layer", "repo", "--repo", "acme/app"},
	} {
		if out, err := followupFenceWrite(t, args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	if got := readFileString(t, repoFile); strings.Contains(got, "allow_public") || strings.Contains(got, "\"2\"") {
		t.Errorf("a narrowing did not land:\n%s", got)
	}
}

func TestAgentSessionFollowupTwoStepLocalThenRepoUnsetRefused(t *testing.T) {
	_, repoFile := followupFence(t, settingsCloudFollowupNode([]string{"1", "2"}, true), "followup:\n  trusted:\n    - \"1\"\n  allow_public: false\n")
	// The write lands but reports "saved, not live yet", which is an error value.
	_, _ = followupFenceWrite(t, "set", "followup.trusted", "--remove", "2", "--layer", "local")
	if !strings.Contains(readFileString(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", "aurora.yaml")), "followup") {
		t.Fatal("the local narrowing must land")
	}
	before := readFileString(t, repoFile)
	for _, key := range []string{"followup.trusted", "followup.allow_public"} {
		_, err := followupFenceWrite(t, "unset", key, "--layer", "repo", "--repo", "acme/app")
		followupFenceRefused(t, err, key)
	}
	if readFileString(t, repoFile) != before {
		t.Error("an unset landed against the local block instead of the node")
	}
}

func TestAgentSessionFollowupUnsetWithAgentWrittenConfigRefused(t *testing.T) {
	f, repoFile := followupFence(t, settingsCloudFollowupNode([]string{"1", "2"}, true), "followup:\n  trusted:\n    - \"1\"\n")
	path := os.Getenv("FUGARO_CONFIG")
	var kept []string
	for _, l := range strings.Split(readFileString(t, path), "\n") {
		if !strings.HasPrefix(l, "budget:") {
			kept = append(kept, l)
		}
	}
	if err := os.WriteFile(path, []byte(strings.Join(kept, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = f
	before := readFileString(t, repoFile)
	_, err := followupFenceWrite(t, "unset", "followup.trusted", "--layer", "repo", "--repo", "acme/app")
	followupFenceRefused(t, err, "followup.trusted")
	if readFileString(t, repoFile) != before {
		t.Error("the unset landed with no node to judge it by")
	}
}
