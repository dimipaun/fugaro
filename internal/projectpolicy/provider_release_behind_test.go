package projectpolicy

import "testing"

// A release behind still checks D1b on the node it reads, so a node must
// carry a written allow_data_to for the provider a routing switch names.
func TestReleaseBehindPassesD1bOnThePublishedNode(t *testing.T) {
	const node = `{"version": 16, "allow_repos": ["github/acme/app"],
		"providers": {"or": {"kind": "anthropic-compat", "base_url": "https://or.example.com/api", "auth": "bearer", "secret": "or-key", "models": ["anthropic/claude-sonnet-5.5"], "allow_data_to": ["*"]}},
		"routing": {"claude": {"via": "openrouter", "models": ["claude-sonnet-5-5"]}}}`
	p, err := decodeStrictNode(t, node)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Providers["or"].AllowDataToWritten() {
		t.Error("published provider list is not written, so a release behind refuses the node")
	}
}

func TestNullProviderListIsNoLongerRefused(t *testing.T) {
	const node = `{"version": 16, "allow_repos": ["github/acme/app"],
		"providers": {"or": {"kind": "anthropic-compat", "base_url": "https://or.example.com/api", "auth": "bearer", "secret": "or-key", "models": ["x/*"], "allow_data_to": null}}}`
	if _, err := decodeStrictNode(t, node); err != nil {
		t.Fatal(err)
	}
}
