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
		if err := refuseLandingPolicyInAnAgentSession("CLAUDECODE", tc.old, tc.new); err == nil {
			t.Errorf("%s: not refused", name)
		}
		if err := refuseLandingPolicyInAnAgentSession("", tc.old, tc.new); err != nil {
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
