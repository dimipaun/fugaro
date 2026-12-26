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
	key := routing.Source{Kind: routing.KindAnthropic}
	bare := routing.Source{Kind: routing.KindProvider, Provider: "or"}
	vertex := routing.Source{Kind: routing.KindVertex}
	mine := routing.Source{Kind: routing.KindLauncherPool}
	full := config.Pool{Name: "x", Members: []string{"a"}}
	spare := config.Pool{Name: "spare", Members: []string{"b"}}
	for name, tc := range map[string]struct {
		chain []routing.Source
		want  []string
	}{
		"a paid one":                  {[]routing.Source{pool("x"), key}, []string{"pool x is empty: m now uses the project's Anthropic key (paid)"}},
		"a free one":                  {[]routing.Source{pool("x"), pool("spare"), key}, []string{"pool x is empty: m now uses pool spare"}},
		"none":                        {[]routing.Source{pool("x"), pool("gone")}, []string{"pool x is empty: no source is left for m"}},
		"a key with no admit":         {[]routing.Source{pool("x"), bare}, []string{"pool x is empty: m now uses the or key (paid)"}},
		"the Anthropic key, no admit": {[]routing.Source{pool("x"), {Kind: routing.KindAnthropic}}, []string{"pool x is empty: m now uses the project's Anthropic key (paid)"}},
		"Vertex, no admit":            {[]routing.Source{pool("x"), vertex}, []string{"pool x is empty: m now uses Vertex (paid)"}},
		"a pool of keys":              {[]routing.Source{pool("x"), pool("keys")}, []string{"pool x is empty: m now uses pool keys (paid)"}},
		"an earlier one":              {[]routing.Source{key, pool("x")}, []string{"pool x is empty: m now uses the project's Anthropic key (paid)"}},
		"past a designation": {[]routing.Source{pool("x"), mine, key}, []string{
			"pool x is empty: m now uses the launcher's pool, then the project's Anthropic key (paid)",
			"runs served from x by designation now use the project's Anthropic key (paid)"}},
		"a launcher-pool route": {[]routing.Source{mine, key}, []string{"runs served from x by designation now use the project's Anthropic key (paid)"}},
	} {
		table := routing.Table{{Match: "m", Chain: tc.chain}}
		gone := config.Pool{Name: "gone"}
		// One paid member makes the pool paid.
		keys := config.Pool{Name: "keys", Members: []string{"b", "k"}}
		creds := []config.Credential{
			{Name: "a", Type: config.CredentialTypeClaudeOAuth},
			{Name: "b", Type: config.CredentialTypeClaudeOAuth},
			{Name: "k", Type: config.CredentialTypeOpenRouter},
		}
		before := &localcfg.Config{Pools: []config.Pool{full, spare, gone, keys}, Credentials: creds, ModelRouting: table}
		after := &localcfg.Config{Pools: []config.Pool{{Name: "x"}, spare, gone, keys}, Credentials: creds, ModelRouting: table}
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

// A pool only the published node holds is typed by the node's credentials.
func TestEmptyPoolWarningsMarkANodeOnlyPaidPool(t *testing.T) {
	table := routing.Table{{Match: "m", Chain: []routing.Source{{Kind: routing.KindPool, Pool: "x"}, {Kind: routing.KindPool, Pool: "theirs"}}}}
	before := &localcfg.Config{Pools: []config.Pool{{Name: "x", Members: []string{"a"}}}, ModelRouting: table}
	after := &localcfg.Config{Pools: []config.Pool{{Name: "x"}}, ModelRouting: table}
	for typ, want := range map[string]string{
		config.CredentialTypeAnthropic:   "pool x is empty: m now uses pool theirs (paid)",
		config.CredentialTypeClaudeOAuth: "pool x is empty: m now uses pool theirs",
	} {
		node := &projectpolicy.Policy{
			CraftCredentials: []config.Credential{{Name: "n", Type: typ}},
			CraftPools:       []config.Pool{{Name: "theirs", Members: []string{"n"}}},
		}
		if got := emptyPoolWarnings(before, after, node); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: %q, want %q", typ, got, want)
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
