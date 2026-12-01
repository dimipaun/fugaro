package craft

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestAPoolStillFailsOverAtAStageBoundary is KS11's half of the pool rules
// (F24, D1668): the flip moved which half HOLDS a provider key's value, not
// which half WALKS a pool that lists one. The run's own gateway names one
// provider per route (R1) and chooses the member at the stage boundary (F20),
// so a pool of provider members is one pool of one half — it crosses nothing,
// the split leaves it alone, and a craft that routes to a provider is repointed
// to the run's half of a pool that DID cross.
func TestAPoolStillFailsOverAtAStageBoundary(t *testing.T) {
	providers := map[string]config.ModelProvider{
		"openrouter": {Kind: config.ModelProviderKind, BaseURL: "https://openrouter.example/api", Auth: "bearer", Secret: "or-key", Models: []string{"deepseek/*"}},
	}
	providersPool := config.Pool{Name: "providers", Owner: "owner@example.com", Members: []string{"or-one", "or-two"}}
	creds := []config.Credential{
		{Name: "or-one", Type: config.CredentialTypeOpenRouter},
		{Name: "or-two", Type: config.CredentialTypeOpenRouter},
		{Name: "sub-one", Type: config.CredentialTypeClaudeOAuth},
	}
	crafts := config.Crafts{Coder: config.Craft{Model: "deepseek/deepseek-v4-flash", Access: "providers"}}

	// One half walks the list, so nothing about it is a crossing and the split
	// has no work: the pool comes back as it was written, and no craft is
	// repointed (F7, D1668).
	pools, access, splits := SplitCrossPathPools([]config.Pool{providersPool}, creds, crafts, nil, providers)
	if len(pools) != 1 || pools[0].Name != providersPool.Name || !slices.Equal(pools[0].Members, providersPool.Members) || access != nil || splits != nil {
		t.Errorf("SplitCrossPathPools = (%+v, %v, %+v), want the pool as it was written and no split: a provider key is the run's own gateway's member although the credentials service holds its value since KS11", pools, access, splits)
	}

	// A pool that DID cross — a provider member beside a subscription one —
	// splits on the same halves it always did, and the provider members are the
	// run's own half's, in the order the pool listed them: that list is what
	// failover walks at a stage boundary (D1632, F24).
	crossed := config.Pool{Name: "mixed", Owner: "owner@example.com", Members: []string{"sub-one", "or-one", "or-two"}}
	crafts.Coder.Access = "mixed"
	pools, access, splits = SplitCrossPathPools([]config.Pool{crossed}, creds, crafts, nil, providers)
	if len(splits) != 1 || len(pools) != 2 {
		t.Fatalf("SplitCrossPathPools = (%+v, %v, %+v), want the crossing pool replaced by two", pools, access, splits)
	}
	halves := map[string]config.Pool{}
	for _, p := range pools {
		halves[p.Name] = p
	}
	runner, ok := halves["mixed-provider"]
	if !ok || !slices.Equal(runner.Members, []string{"or-one", "or-two"}) {
		t.Errorf("mixed-provider = %+v (present %v), want the pool's provider members in their own order: the run's gateway walks that list", runner, ok)
	}
	claude, ok := halves["mixed-claude"]
	if !ok || !slices.Equal(claude.Members, []string{"sub-one"}) {
		t.Errorf("mixed-claude = %+v (present %v), want the pool's subscription member alone", claude, ok)
	}
	// The coder runs a model the openrouter entry claims, and a provider route
	// is the run's own gateway's however the key is held: it is repointed to
	// the half that walks its member, which is what keeps its failover at a
	// stage boundary rather than moving it to the service.
	if got := access[config.CraftCoder]; got != "mixed-provider" {
		t.Errorf("crafts.coder.access = %q, want mixed-provider: the openrouter entry claims that model, and the run names one provider per route (R1)", got)
	}
}
