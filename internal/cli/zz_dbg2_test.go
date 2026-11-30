package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/runindex"
)

const zzProfilesYAML = "profiles:\n  standard: { provider: github, cpu: 4, memory: 8Gi, timeout_class: 6h, allow_repos: [github/acme/app] }\n"

func zzProfileNode() map[string]any {
	n := v7Node()
	n["profiles"] = map[string]any{
		"standard": map[string]any{
			"provider": "github", "cpu": 4, "memory": "8Gi", "timeout_class": "6h",
			"allow_repos": []string{"github/acme/app"},
		},
	}
	return n
}

func zzRepeat(t *testing.T, node map[string]any, local bool, label string) {
	t.Helper()
	r := newConvergeRig(t, node)
	if local {
		r.appendConfig(t, zzProfilesYAML)
	}
	r.fs.SetDatabase("us-east5")
	r.fs.Set(runindex.SummaryCollection, runindex.SummaryDocument, map[string]any{"version": int64(runindex.Version), "complete": true})
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	if _, eo, err := executeStdin(t, "aurora\n", "update"); err != nil {
		t.Fatalf("%s settle: %v\n%s", label, err, eo)
	}
	before := len(noopTerraformCalls(t, r.initRig))
	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("%s repeat: %v\n%s", label, err, errOut)
	}
	var plans []string
	for _, c := range noopTerraformCalls(t, r.initRig)[before:] {
		if len(c.Args) > 0 && (c.Args[0] == "plan" || c.Args[0] == "apply") {
			plans = append(plans, c.Args[0]+"@"+filepath.Base(c.Dir))
		}
	}
	t.Logf("%s plans=%v", label, plans)
	for _, line := range strings.Split(out+errOut, "\n") {
		if strings.Contains(line, "shared") || strings.Contains(line, "No changes") || strings.Contains(line, "retire") {
			t.Logf("%s | %s", label, line)
		}
	}
}

func TestZZDebugPolicyRead(t *testing.T) {
	t.Run("plain", func(t *testing.T) { zzRepeat(t, v7Node(), false, "plain") })
	t.Run("profile-node", func(t *testing.T) { zzRepeat(t, zzProfileNode(), false, "profile-node") })
	t.Run("profile-local", func(t *testing.T) { zzRepeat(t, zzProfileNode(), true, "profile-local") })
}
