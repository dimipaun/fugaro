package cli

//fugaro:labels orchestrator,project

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func landingNode(p projectpolicy.LandingPolicy) *projectpolicy.Policy {
	return &projectpolicy.Policy{LandingPolicy: p}
}

func TestSettingsLandingPolicyLoosens(t *testing.T) {
	for _, tc := range []struct {
		old, new string
		want     bool
	}{
		{"manual", "signed-all", true},
		{"signed-all", "signed-sensitive", true},
		{"signed-sensitive", "in-job", true},
		{"in-job", "manual", false},
		{"later", "in-job", true},
		{"signed-all", "later", false},
	} {
		if got := settingsLoosens("landing_policy", tc.old, tc.new); got != tc.want {
			t.Errorf("%s -> %s: loosens = %v", tc.old, tc.new, got)
		}
	}
	for _, mode := range []string{"set", "unset"} {
		if settingsAgentKeepRefusal("landing_policy", "signed-all", "in-job", mode) == "" {
			t.Errorf("%s: an agent session is not refused", mode)
		}
	}
	if settingsAgentKeepRefusal("landing_policy", "in-job", "manual", "set") != "" {
		t.Error("a tightening is refused")
	}
}

func TestSettingsLandingPolicyLoosensInAnAgentSession(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "settings", "set", "landing_policy", "signed-all"); err != nil && !strings.Contains(err.Error(), "is saved") {
		t.Fatal(err)
	}
	before, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDECODE", "1")
	for _, args := range [][]string{
		{"settings", "set", "landing_policy", "in-job"},
		{"settings", "unset", "landing_policy"},
	} {
		if _, _, err := execute(t, args...); err == nil || strings.Contains(err.Error(), "unknown") {
			t.Errorf("%v: %v", args, err)
		}
	}
	if after, _ := os.ReadFile(f.path); string(after) != string(before) {
		t.Errorf("the file changed:\n%s", after)
	}
}

// An explicit publish is no way around the session's refusal, a first publish
// and a dropped key included. Every `fugaro update` path asks policyLoosening.
func TestSettingsLandingPolicyLoosensOnPublish(t *testing.T) {
	for name, tc := range map[string]struct{ old, new *projectpolicy.Policy }{
		"raised":        {landingNode("signed-all"), landingNode("in-job")},
		"from unset":    {landingNode(""), landingNode("signed-all")},
		"first publish": {nil, landingNode("in-job")},
		"dropped":       {landingNode("manual"), landingNode("")},
	} {
		if err := refuseOrchestratorPolicyInAnAgentSession("CLAUDECODE", tc.old, tc.new); err == nil {
			t.Errorf("%s: not refused", name)
		}
		if err := refuseOrchestratorPolicyInAnAgentSession("", tc.old, tc.new); err != nil {
			t.Errorf("%s: the owner was refused: %v", name, err)
		}
		if tc.old != nil && len(policyLooseningBetween(tc.old, tc.new, nil)) != 1 {
			t.Errorf("%s: update sees %v", name, policyLooseningBetween(tc.old, tc.new, nil))
		}
	}
	// A tightening is nobody's loosening, on either path.
	if got := policyLooseningBetween(landingNode("in-job"), landingNode("manual"), nil); len(got) != 0 {
		t.Errorf("tightening = %v", got)
	}
}

func TestUnsetIsTheDefaultWhenLoosening(t *testing.T) {
	if got := policyLoosening(landingNode(""), landingNode("manual")); len(got) != 0 {
		t.Errorf("stating the default = %v", got)
	}
	if got := policyLoosening(landingNode(""), landingNode("signed-all")); len(got) != 1 {
		t.Errorf("above the default = %v", got)
	}
}

// A publish from a machine that does not state the key keeps the node's, and a
// value only the file states is drift `fugaro update` publishes.
func TestPublishKeepsLandingPolicy(t *testing.T) {
	f := newProjectFixture(t, "")
	stateless, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "settings", "set", "landing_policy", "signed-all"); err != nil && !strings.Contains(err.Error(), "is saved") {
		t.Fatal(err)
	}
	for _, restore := range []bool{false, true} {
		if restore {
			if err := os.WriteFile(f.path, stateless, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
			t.Fatal(err)
		}
		if got := publishedPolicy(t, f).LandingPolicy; got != "signed-all" {
			t.Fatalf("restore=%v: landing_policy = %q", restore, got)
		}
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	drifts := func() bool {
		return slices.ContainsFunc(policyConfigDrift(lc, publishedPolicy(t, f), nil), func(d policyDrift) bool { return d.Member == "landing_policy" })
	}
	if drifts() {
		t.Error("drift with nothing stated")
	}
	lc.LandingPolicy = "manual"
	if !drifts() {
		t.Error("no drift for a value the node does not carry")
	}
}

// The publish command itself holds an agent session to the fence, managed
// project or not.
func TestLandingPolicyAgentPublish(t *testing.T) {
	f := newProjectFixture(t, "")
	withStorageEndpoint(t, f)
	stated := func(v string) {
		t.Helper()
		t.Setenv("CLAUDECODE", "")
		if out, _, err := execute(t, "settings", "set", "landing_policy", v, "--no-apply"); err != nil {
			t.Fatalf("the owner's write: %v\n%s", err, out)
		}
	}
	stated("signed-all")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the owner's publish: %v\n%s", err, out)
	}
	before := nodeOf(t, f.db)
	stated("in-job")
	t.Setenv("CLAUDECODE", "1")
	if _, _, err := executeStdin(t, "", "project", "policy", "publish"); err == nil || !strings.Contains(err.Error(), "loosens landing_policy") {
		t.Fatalf("an agent session loosened it: %v", err)
	}
	if nodeOf(t, f.db) != before {
		t.Error("the refused publish moved the node")
	}
	stated("manual")
	t.Setenv("CLAUDECODE", "1")
	if out, _, err := executeStdin(t, "", "project", "policy", "publish"); err != nil {
		t.Fatalf("a tightening was refused: %v\n%s", err, out)
	}
	if got := publishedPolicy(t, f).LandingPolicy; got != "manual" {
		t.Errorf("landing_policy = %q", got)
	}
}

func TestLandingPolicyManagedAgentPublishTightens(t *testing.T) {
	newManagedPolicyFixture(t, "landing_policy: in-job\n")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the owner's publish: %v\n%s", err, out)
	}
	if out, _, err := execute(t, "settings", "set", "landing_policy", "signed-sensitive", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Setenv("CLAUDECODE", "1")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("a tightening was refused: %v\n%s", err, out)
	}
	t.Setenv("CLAUDECODE", "")
	if out, _, err := execute(t, "settings", "set", "landing_policy", "in-job", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Setenv("CLAUDECODE", "1")
	_, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatal("a loosening was admitted")
	}
	gateRefusal(t, err, policyCapRule)
}

// A file silent about the key is measured against the published value.
func TestLandingPolicyAgentTightensASilentFile(t *testing.T) {
	f := newProjectFixture(t, "")
	node := staleBudgetNode()
	node["landing_policy"] = "signed-sensitive"
	f.db.Set(projectpolicy.PathShared(), node)
	t.Setenv("CLAUDECODE", "1")
	if out, _, err := execute(t, "settings", "set", "landing_policy", "in-job", "--no-apply"); err == nil {
		t.Fatalf("a loosening of the published value was written:\n%s", out)
	}
	if out, _, err := execute(t, "settings", "set", "landing_policy", "signed-all", "--no-apply"); err != nil {
		t.Fatalf("a tightening was refused: %v\n%s", err, out)
	}
}

func TestLandingPolicyAgentUnreadablePublishedValue(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), "not a policy")
	t.Setenv("CLAUDECODE", "1")
	if _, _, err := execute(t, "settings", "set", "landing_policy", "signed-all", "--no-apply"); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("an unreadable node was no refusal: %v", err)
	}
	if out, _, err := execute(t, "settings", "set", "landing_policy", "manual", "--no-apply"); err != nil {
		t.Fatalf("the strictest value was refused: %v\n%s", err, out)
	}
}

// The key never enters the file the project shares, and a machine that does
// not state it shows the published value.
func TestLandingPolicyStaysOffTheSharedFile(t *testing.T) {
	f := newProjectFixture(t, "")
	if out, _, err := execute(t, "settings", "set", "landing_policy", "signed-all", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	const line = "landing_policy: signed-all\n"
	shared, err := os.ReadFile(f.path)
	if err != nil || strings.Contains(string(shared), "landing_policy") {
		t.Errorf("the shared file holds the key: %v\n%s", err, shared)
	}
	if local, err := os.ReadFile(localcfg.LocalHalfPath(f.path)); err != nil || !strings.Contains(string(local), line) {
		t.Errorf("the local file does not hold the key: %v\n%s", err, local)
	}
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	setConfigJoined(t, f.path, func(s string) string { return strings.Replace(s, line, "", 1) })
	out, _, err := execute(t, "settings", "get", "landing_policy")
	if err != nil || !strings.Contains(out, "signed-all") || !strings.Contains(out, "policy") {
		t.Errorf("another machine reads %v\n%s", err, out)
	}
}

// A machine behind the published policy publishes a setting the node holds no
// value for, and one behind on other members too keeps it and says so.
func TestUpdatePolicyBehindWithASettingTheNodeLacks(t *testing.T) {
	behind := func(s string) string {
		kept := slices.DeleteFunc(strings.SplitAfter(s, "\n"), func(l string) bool { return strings.HasPrefix(l, "policy_generation:") })
		return strings.Join(kept, "") + "policy_generation: etag-from-an-earlier-publish\n"
	}
	for name, tc := range map[string]struct {
		extra string
		held  func(*projectpolicy.Policy) bool
	}{
		"landing_policy":             {"landing_policy: signed-all\n", func(p *projectpolicy.Policy) bool { return p.LandingPolicy == "signed-all" }},
		"orchestrator_runs_per_task": {"orchestrator_runs_per_task: 3\n", func(p *projectpolicy.Policy) bool { return p.RunsPerTask == 3 }},
		"orchestrator_deadlines": {"orchestrator_deadlines: {review: 45m}\n", func(p *projectpolicy.Policy) bool {
			return p.OrchestratorDeadlines != nil && p.OrchestratorDeadlines.Review == "45m"
		}},
		"local_runs": {"local_runs: {mode: no-secrets}\n", func(p *projectpolicy.Policy) bool {
			return p.LocalRuns != nil && p.LocalRuns.Mode == "no-secrets"
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newProjectFixture(t, "")
			pinStdinTerminal(t, true)
			if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			setConfig(t, f, func(s string) string { return s + tc.extra })
			setConfigJoined(t, f.path, behind)
			out, err := newMigrationRig(t, f, &initOptions{}).apply(t, true)
			if err != nil {
				t.Fatalf("the update stopped: %v\n%s", err, out)
			}
			if !tc.held(publishedPolicy(t, f)) {
				t.Errorf("%s was not published:\n%s", name, out)
			}

			f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
			blockBudgetConfig(t, f)
			setConfigJoined(t, f.path, behind)
			out, err = newMigrationRig(t, f, &initOptions{}).apply(t, true)
			if err != nil || !strings.Contains(out, "kept "+name) {
				t.Fatalf("want the setting kept: %v\n%s", err, out)
			}
			if got := nodeCeiling(t, f); got != 9 {
				t.Errorf("the node's ceiling is %v, want 9", got)
			}
			if out, err := newMigrationRig(t, f, &initOptions{}).apply(t, true); err != nil {
				t.Fatalf("the next update: %v\n%s", err, out)
			}
			if !tc.held(publishedPolicy(t, f)) {
				t.Errorf("%s was not published after the re-seed", name)
			}
		})
	}
}

func TestReseedOrchestratorDeadlinesTakesTheNodesValue(t *testing.T) {
	doc := []byte("orchestrator_deadlines:\n  ready: 1h\n  review: 45m\n")
	lc := &localcfg.Config{OrchestratorDeadlines: &projectpolicy.OrchestratorDeadlines{Ready: "1h", Review: "45m"}}
	node := &projectpolicy.Policy{OrchestratorDeadlines: &projectpolicy.OrchestratorDeadlines{Review: "1d", Landing: "5m"}}
	out, _, hand := reseedPolicyKeys(doc, lc, node, []string{"orchestrator_deadlines"}, reseedOwnEdit{})
	if len(hand) != 0 || !strings.Contains(string(out), "review: 1d") || !strings.Contains(string(out), "ready: 1h") {
		t.Errorf("hand=%v\n%s", hand, out)
	}
	if *lc.OrchestratorDeadlines != (projectpolicy.OrchestratorDeadlines{Ready: "1h", Review: "1d"}) {
		t.Errorf("config = %+v", lc.OrchestratorDeadlines)
	}
}
