package cli

//fugaro:labels accounts

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
)

func TestEmptyPoolWarningsNameTheNextSource(t *testing.T) {
	pool := func(name string) routing.Source { return routing.Source{Kind: routing.KindPool, Pool: name} }
	admit := []string{"acme/app"}
	key := routing.Source{Kind: routing.KindAnthropic, Admit: admit}
	nobody := routing.Source{Kind: routing.KindProvider, Provider: "or"}
	mine := routing.Source{Kind: routing.KindLauncherPool}
	full := config.Pool{Name: "x", Members: []string{"a"}}
	spare := config.Pool{Name: "spare", Members: []string{"b"}}
	for name, tc := range map[string]struct {
		chain []routing.Source
		want  []string
	}{
		"a paid one":       {[]routing.Source{pool("x"), key}, []string{"pool x is empty: m now uses the project's Anthropic key (paid)"}},
		"a free one":       {[]routing.Source{pool("x"), pool("spare"), key}, []string{"pool x is empty: m now uses pool spare"}},
		"none":             {[]routing.Source{pool("x"), pool("gone")}, []string{"pool x is empty: no source is left for m"}},
		"a key nobody has": {[]routing.Source{pool("x"), nobody}, []string{"pool x is empty: no source is left for m"}},
		"an earlier one":   {[]routing.Source{key, pool("x")}, []string{"pool x is empty: m now uses the project's Anthropic key (paid)"}},
		"past a designation": {[]routing.Source{pool("x"), mine, key}, []string{
			"pool x is empty: m now uses the launcher's pool, then the project's Anthropic key (paid)",
			"runs served from x by designation now use the project's Anthropic key (paid)"}},
		"a launcher-pool route": {[]routing.Source{mine, key}, []string{"runs served from x by designation now use the project's Anthropic key (paid)"}},
	} {
		table := routing.Table{{Match: "m", Chain: tc.chain}}
		gone := config.Pool{Name: "gone"}
		before := &localcfg.Config{Pools: []config.Pool{full, spare, gone}, ModelRouting: table}
		after := &localcfg.Config{Pools: []config.Pool{{Name: "x"}, spare, gone}, ModelRouting: table}
		if got := emptyPoolWarnings(before, after, nil); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
		// The published routes, where the config states none.
		node := &projectpolicy.Policy{ModelRouting: &projectpolicy.ModelRouting{Entries: table}}
		before.ModelRouting, after.ModelRouting = nil, nil
		if got := emptyPoolWarnings(before, after, node); !slices.Equal(got, tc.want) {
			t.Errorf("%s, published routes: %q, want %q", name, got, tc.want)
		}
		if got := emptyPoolWarnings(after, after, node); got != nil {
			t.Errorf("%s: an edit that empties nothing warns: %q", name, got)
		}
	}
}

// A development build never moves the service, so the hold stands.
func TestEmptyPoolHoldIsTheEffortHold(t *testing.T) {
	if releaseVersion() != "" {
		t.Skip("a release build")
	}
	if got := emptyPoolHold(t.Context(), &localcfg.Config{}); got != credentialsDevBuildHeld {
		t.Errorf("emptyPoolHold = %q", got)
	}
}
