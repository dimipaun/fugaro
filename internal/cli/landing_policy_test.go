package cli

//fugaro:labels orchestrator,project

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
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
		"from unset":    {landingNode(""), landingNode("in-job")},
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
		t.Errorf("tightening the default = %v", got)
	}
	if got := policyLoosening(landingNode(""), landingNode("signed-sensitive")); len(got) != 0 {
		t.Errorf("stating the default = %v", got)
	}
	if got := policyLoosening(landingNode(""), landingNode("in-job")); len(got) != 1 {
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

// A `manual` that only this machine's file states is no agent's to loosen, and
// any publish puts it on the node.
func TestLandingPolicyUnpublishedManualStays(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	if out, _, err := execute(t, "settings", "set", "landing_policy", "manual", "--no-apply"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Setenv("CLAUDECODE", "1")
	for _, args := range [][]string{{"set", "landing_policy", "signed-sensitive"}, {"unset", "landing_policy"}} {
		if out, _, err := execute(t, append([]string{"settings"}, args...)...); err == nil || !strings.Contains(err.Error(), "owner's to decide") {
			t.Errorf("%v: %v\n%s", args, err, out)
		}
	}
	t.Setenv("CLAUDECODE", "")
	// The command `fugaro update` names: a second `settings set` of the same value
	// publishes nothing.
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := publishedPolicy(t, f).LandingPolicy; got != "manual" {
		t.Errorf("landing_policy = %q", got)
	}
}

// `fugaro update` says that landing is on where nobody ever said whether it may
// be, and what to run to keep it off.
func TestUpdateNamesTheLandingDefault(t *testing.T) {
	const on, off = "Ready pull requests now land by themselves. To keep landing by hand: `", " settings set landing_policy manual`"
	for name, tc := range map[string]struct {
		node   any
		raised any
		mine   projectpolicy.LandingPolicy
		want   []string
	}{
		"never published":               {node: map[string]any{}, raised: 10, want: []string{on, off}},
		"the daemon cannot land yet":    {node: map[string]any{}, raised: 9},
		"never raised":                  {node: map[string]any{}},
		"the orchestrator switched off": {node: map[string]any{"orchestrator_enabled": false}, raised: 10},
		"published":                     {node: map[string]any{"landing_policy": "signed-sensitive"}, raised: 10},
		"published by hand":             {node: map[string]any{"landing_policy": "manual"}, raised: 10},
		"no node, which is manual":      {raised: 10},
		"manual in this file alone":     {node: map[string]any{}, raised: 10, mine: "manual", want: []string{"landing_policy: manual is in your file only", " project policy publish`"}},
		"signed-all in this file alone": {node: map[string]any{}, raised: 10, mine: "signed-all", want: []string{"landing_policy: signed-all is in your file only"}},
		"in-job in this file alone":     {node: map[string]any{}, raised: 10, mine: "in-job", want: []string{on, off}},
	} {
		t.Run(name, func(t *testing.T) {
			r, db := stampRig(t)
			db.Set(projectpolicy.PathRulesMarker(), projectpolicy.PolicyRulesVersion)
			db.Set(projectpolicy.PathShared(), nil)
			if extra, ok := tc.node.(map[string]any); ok {
				node := staleBudgetNode()
				maps.Copy(node, extra)
				db.Set(projectpolicy.PathShared(), node)
			}
			db.Set(orchestrator.RaisedPath, tc.raised)
			e := stampEngine(t, r, &initOptions{door: updateDoor.name})
			e.lc.LandingPolicy = tc.mine
			var out bytes.Buffer
			e.r.w = &out
			e.nameLandingDefault(t.Context())
			if got := out.String(); (got == "") != (tc.want == nil) || strings.Count(got, "\n") > 1 || len(got) > 141 {
				t.Errorf("said %q", got)
			}
			for _, want := range tc.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("said %q, want %q", out.String(), want)
				}
			}
		})
	}
}

// The whole update says it, and the two commands it and the release notes name
// publish the word: `settings set` a new value, here and below, and `project
// policy publish` one the file holds already (TestLandingPolicyUnpublishedManualStays).
func TestUpdateSaysLandingIsOnUntilTheWordIsPublished(t *testing.T) {
	node := staleNode(t)
	node["version"] = projectpolicy.Version
	r := newConvergeRig(t, node)
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	seedCredentialsService(t, r.imagesRig, oldCredentialsRef(convergePrev))
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(), "intake": intakeServiceOutput(),
	})}
	r.save(t)
	r.db.Set(orchestrator.RaisedPath, 10)
	currentRelease(t)
	fakeTerminal(t)
	const line = "Ready pull requests now land by themselves."
	run := func(args ...string) string {
		t.Helper()
		out, errOut, err := executeStdin(t, "", args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s%s", args, err, out, errOut)
		}
		return out + errOut
	}
	if s := run("update"); !strings.Contains(s, line) {
		t.Errorf("the update does not say it:\n%s", s)
	}
	published := func() any {
		n, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any)
		return n["landing_policy"]
	}
	if got := published(); got != nil {
		t.Fatalf("the update published %v", got)
	}
	run("settings", "set", "landing_policy", "manual")
	if got := published(); got != "manual" {
		t.Errorf("`settings set` left %v published", got)
	}
	if s := run("update"); strings.Contains(s, line) {
		t.Errorf("said again after the word was published:\n%s", s)
	}
}

// Set between `brew upgrade` and `fugaro update`, on the node of the release
// behind, `manual` is published before landing can turn on.
func TestLandingPolicySetBeforeTheUpdateIsPublished(t *testing.T) {
	r := newConvergeRig(t, staleNode(t))
	currentRelease(t)
	fakeTerminal(t)
	if out, errOut, err := executeStdin(t, "", "settings", "set", "landing_policy", "manual"); err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if n, _ := r.db.Value(projectpolicy.PathShared()).(map[string]any); n["landing_policy"] != "manual" {
		t.Errorf("published %v", n["landing_policy"])
	}
}

// With nothing published the daemon is at manual, and that is what is shown.
func TestSettingsShowLandingOfAMissingNode(t *testing.T) {
	f := newProjectFixture(t, "")
	shows := func(when, want string) {
		t.Helper()
		out, _, err := execute(t, "settings", "get", "landing_policy", "--json")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		var doc struct {
			Settings []struct{ Value string }
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc.Settings) != 1 || !strings.Contains(doc.Settings[0].Value, want) {
			t.Errorf("%s: %v, want %q:\n%s", when, err, want, out)
		}
	}
	shows("no node", "manual")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	shows("a node without the key", "signed-sensitive")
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

// A machine behind the published policy adds a setting the node holds no value
// for in one update, beside a re-seed or alone, and puts nothing else of its
// older config on the node.
func TestUpdatePolicyBehindWithASettingTheNodeLacks(t *testing.T) {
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
		for _, budget := range []float64{5, 9} {
			t.Run(fmt.Sprintf("%s/%v", name, budget), func(t *testing.T) {
				f := behindATeammate(t, tc.extra, func(node map[string]any) {
					node["budget"].(map[string]any)["per_run_usd"] = budget
				})
				out, err := newMigrationRig(t, f, &initOptions{}).apply(t, true)
				if err != nil {
					t.Fatalf("the update stopped: %v\n%s", err, out)
				}
				p := publishedPolicy(t, f)
				if !tc.held(p) {
					t.Errorf("one update did not publish %s:\n%s", name, out)
				}
				if p.Budget.PerRunUSD != budget {
					t.Errorf("the node's ceiling is %v, want the teammate's %v", p.Budget.PerRunUSD, budget)
				}
				theirs := p.Providers["openrouter"]
				if !slices.Contains(theirs.Models, "qwen/*") || theirs.BaseURL != "https://eu.openrouter.ai/api/v1" || theirs.RequireZDR == nil || !*theirs.RequireZDR {
					t.Errorf("the teammate's provider is now %+v", theirs)
				}
				if _, ok := p.Providers["theirs"]; !ok {
					t.Error("the provider only the node holds is gone")
				}
				lc, err := localcfg.Load(f.path)
				if err != nil {
					t.Fatal(err)
				}
				if lc.Budget.PerRunUSD != budget || lc.PolicyGeneration != nodeETag(t, f) {
					t.Errorf("the file states %v at %q, want %v at %q", lc.Budget.PerRunUSD, lc.PolicyGeneration, budget, nodeETag(t, f))
				}
			})
		}
	}
}

// Where the node states a value it wins, member by member, and the file takes it.
func TestUpdatePolicyBehindKeepsThePublishedSettings(t *testing.T) {
	f := behindATeammate(t, "landing_policy: signed-all\norchestrator_runs_per_task: 9\n"+
		"orchestrator_deadlines:\n  ready: 1h\n  review: 45m\nlocal_runs:\n  mode: all\n  repos:\n    github/acme/app: \"off\"\n",
		func(node map[string]any) {
			node["landing_policy"], node["orchestrator_runs_per_task"] = "manual", 2
			node["orchestrator_deadlines"] = map[string]any{"review": "1d"}
			node["local_runs"] = map[string]any{"mode": "no-secrets"}
		})
	out, err := newMigrationRig(t, f, &initOptions{}).apply(t, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.LandingPolicy != "manual" || p.RunsPerTask != 2 || p.LocalRuns.Mode != "no-secrets" || p.LocalRuns.Repos["github/acme/app"] != "off" ||
		*p.OrchestratorDeadlines != (projectpolicy.OrchestratorDeadlines{Ready: "1h", Review: "1d"}) {
		t.Errorf("the node is %q %d %+v %+v\n%s", p.LandingPolicy, p.RunsPerTask, p.LocalRuns, p.OrchestratorDeadlines, out)
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if lc.LandingPolicy != "manual" || lc.RunsPerTask != 2 || lc.LocalRuns.Mode != "no-secrets" || lc.OrchestratorDeadlines.Review != "1d" {
		t.Errorf("the file is %q %d %+v %+v", lc.LandingPolicy, lc.RunsPerTask, lc.LocalRuns, lc.OrchestratorDeadlines)
	}
}

// A loosening stays the owner's own step on this path too.
func TestUpdatePolicyBehindCutsALoosening(t *testing.T) {
	for name, tc := range map[string]struct {
		extra  string
		agent  bool
		budget float64
	}{
		"no terminal":            {"landing_policy: in-job\n", false, 5},
		"no terminal, re-seed":   {"orchestrator_runs_per_task: 9\n", false, 9},
		"agent session":          {"orchestrator_runs_per_task: 9\n", true, 5},
		"agent session, re-seed": {"landing_policy: in-job\n", true, 9},
	} {
		t.Run(name, func(t *testing.T) {
			f := behindATeammate(t, tc.extra, func(node map[string]any) {
				node["budget"].(map[string]any)["per_run_usd"] = tc.budget
			})
			before := nodeOf(t, f.db)
			pinStdinTerminal(t, false)
			h := newMigrationRig(t, f, &initOptions{})
			if tc.agent {
				t.Setenv("CLAUDECODE", "1")
			}
			out, err := h.apply(t, true)
			if tc.agent && err == nil {
				t.Errorf("the session was not refused:\n%s", out)
			}
			if !tc.agent && !strings.Contains(out, "a widening needs a terminal") {
				t.Errorf("the cut is not said: %v\n%s", err, out)
			}
			if nodeOf(t, f.db) != before {
				t.Errorf("the loosening reached the node:\n%s", out)
			}
		})
	}
}

// behindATeammate is a machine whose config adds extra and was written from an
// older node than the published one, where a teammate changed a provider, added
// another and made edit.
func behindATeammate(t *testing.T, extra string, edit func(node map[string]any)) *projectFixture {
	t.Helper()
	f := newProjectFixture(t, "")
	pinStdinTerminal(t, true)
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	blockBudgetConfig(t, f)
	setConfigJoined(t, f.path, func(s string) string {
		kept := slices.DeleteFunc(strings.SplitAfter(s, "\n"), func(l string) bool { return strings.HasPrefix(l, "policy_generation:") })
		return strings.Join(kept, "") + "policy_generation: etag-from-an-earlier-publish\n" + extra
	})
	node := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	providers := node["providers"].(map[string]any)
	providers["theirs"] = maps.Clone(providers["openrouter"].(map[string]any))
	theirs := maps.Clone(providers["openrouter"].(map[string]any))
	theirs["models"] = []any{"deepseek/*", "qwen/*"}
	theirs["base_url"], theirs["require_zdr"] = "https://eu.openrouter.ai/api/v1", true
	providers["openrouter"] = theirs
	providers["theirs"].(map[string]any)["models"] = []any{"mistral/*"}
	providers["theirs"].(map[string]any)["secret"] = "theirs-key"
	edit(node)
	f.db.Set(projectpolicy.PathShared(), node)
	return f
}

func TestReseedOrchestratorDeadlinesTakesTheNodesValue(t *testing.T) {
	doc := []byte("orchestrator_deadlines:\n  ready: 1h\n  review: 45m\n")
	lc := &localcfg.Config{OrchestratorDeadlines: &projectpolicy.OrchestratorDeadlines{Ready: "1h", Review: "45m"}}
	node := &projectpolicy.Policy{OrchestratorDeadlines: &projectpolicy.OrchestratorDeadlines{Ready: "1h", Review: "1d", Landing: "5m"}}
	out, _, hand := reseedPolicyKeys(doc, lc, node, []string{"orchestrator_deadlines"}, reseedOwnEdit{})
	if len(hand) != 0 || !strings.Contains(string(out), "review: 1d") || !strings.Contains(string(out), "ready: 1h") {
		t.Errorf("hand=%v\n%s", hand, out)
	}
	if *lc.OrchestratorDeadlines != (projectpolicy.OrchestratorDeadlines{Ready: "1h", Review: "1d"}) {
		t.Errorf("config = %+v", lc.OrchestratorDeadlines)
	}
}
