package config

import "testing"

func TestProviderAllowsEveryRepo(t *testing.T) {
	for _, allow := range [][]string{nil, {"*"}, {"acme/other"}} {
		p := claudeRoute(allow)
		if !p.AllowsData("acme/app") {
			t.Errorf("allow_data_to %v: AllowsData = false, want true", allow)
		}
	}
}

func TestRoutingClaudeNeedsNoList(t *testing.T) {
	switchOn := &Routing{Claude: &RoutingClaude{Via: RouteOpenRouter, Models: []string{canonicalClaude}}}
	for _, allow := range [][]string{nil, {"acme/other"}} {
		providers := map[string]ModelProvider{"openrouter": claudeRoute(allow)}
		if ps := CheckRouting(switchOn, providers, "routing"); len(ps) != 0 {
			t.Errorf("allow_data_to %v: problems = %s, want none", allow, problemsText(ps))
		}
		if route, _, ok := RoutingClaudeFor(switchOn.Claude, canonicalClaude, providers); !ok || route != "openrouter" {
			t.Errorf("allow_data_to %v: RoutingClaudeFor = (%q, %v), want openrouter", allow, route, ok)
		}
	}
}
